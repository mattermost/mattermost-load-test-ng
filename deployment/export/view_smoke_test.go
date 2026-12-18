// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

//go:build viewersmoke

// The viewer smoke test needs docker (and network access to pull images):
//
//	go test -tags viewersmoke -run TestViewerSmoke -timeout 20m ./deployment/export/

package export

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/stretchr/testify/require"
)

func emptyTarZst(t *testing.T, file string) {
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	require.NoError(t, err)
	tw := tar.NewWriter(zw)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}))
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(file, buf.Bytes(), 0o644))
}

func TestViewerSmoke(t *testing.T) {
	ctx := context.Background()
	base, err := os.MkdirTemp("", "ltview-smoke")
	require.NoError(t, err)
	root := filepath.Join(base, "cluster", "20261201T120000Z")
	write := func(name, content string) {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}

	// Data older than 4 hours, so the stores' long-term read paths are used.
	sample := time.Now().Add(-48 * time.Hour).Truncate(time.Minute)
	run := terraform.RunWindow{Label: "lt0-base", Start: sample.Add(-30 * time.Minute), Stop: sample.Add(30 * time.Minute)}

	set := newMetricSet()
	for i := 0; i < 60; i++ {
		set.add("cloudwatch_rds_cpu_utilization_average", map[string]string{"name": "db-1", "role": "db"}, sample.Add(time.Duration(i-30)*time.Minute), float64(i))
	}
	st := newStore(root, nil, nil)
	require.NoError(t, putMetricSet(ctx, st, CompAWSCloudWatch, set))

	emptyTarZst(t, filepath.Join(root, "loki.tar.zst"))
	emptyTarZst(t, filepath.Join(root, "pyroscope.tar.zst"))
	write("configs/loki.yml", terraform.LokiConfig)
	write("configs/pyroscope.yml", "pyroscopedb:\n  data_path: /var/lib/pyroscope/data\n")
	write("grafana/datasources.json", `[{"uid":"P1","name":"loadtest-source","type":"prometheus","isDefault":true,"jsonData":{"timeInterval":"5s"}},{"uid":"L1","name":"Loki","type":"loki"}]`)
	write("grafana/dashboards/mm.json", `{"dashboard":{"id":3,"uid":"mm","title":"Mattermost Performance","refresh":"5s","panels":[]},"meta":{"folderTitle":"General"}}`)
	write("mattermost/summary.json", `{"generated_at":"2026-12-01T12:00:00Z","mattermost_version":"10.11.0","totals":{"users_total":10}}`)
	write("mattermost/teams.csv", "id,name,members\na,team-a,10\nb,team-b,3\n")

	m := Manifest{
		FormatVersion: ManifestFormatVersion, ExportID: "20261201T120000Z", ClusterName: "cluster", CreatedAt: time.Now().UTC(),
		Runs:     []terraform.RunWindow{run},
		Versions: map[string]string{"prometheus": "2.55.1", "grafana": "11.6.1", "loki": "3.2.0", "pyroscope": "1.7.1"},
		DataDirs: map[string]string{CompLoki: terraform.LokiDataDir, CompPyroscope: terraform.PyroscopeDataDir},
	}
	data, err := json.Marshal(m)
	require.NoError(t, err)
	write(ManifestName, string(data))

	// No port: the viewer picks a free one away from the standard ports.
	grafana, err := View(ctx, ViewOptions{Source: root})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = View(context.Background(), ViewOptions{Source: root, Down: true})
		os.RemoveAll(base)
	})

	get := func(path string) (int, []byte) {
		resp, err := http.Get(grafana + path)
		if err != nil {
			return 0, nil
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}
	waitFor := func(what string, cond func() bool) {
		deadline := time.Now().Add(5 * time.Minute)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(3 * time.Second)
		}
	}

	waitFor("grafana", func() bool { code, _ := get("/api/health"); return code == 200 })

	waitFor("dashboards", func() bool {
		_, body := get("/api/search?type=dash-db")
		s := string(body)
		return strings.Contains(s, "AWS (exported)") && strings.Contains(s, "Mattermost summary") &&
			strings.Contains(s, "Mattermost Performance") && strings.Contains(s, `"folderTitle":"Load test export"`)
	})

	// Backfilled AWS metrics, through the exported Prometheus datasource.
	q := url.Values{"query": {`count_over_time(cloudwatch_rds_cpu_utilization_average{name="db-1"}[2h])`}, "time": {fmt.Sprint(sample.Add(31 * time.Minute).Unix())}}
	waitFor("prometheus", func() bool {
		code, body := get("/api/datasources/proxy/uid/P1/api/v1/query?" + q.Encode())
		return code == 200 && strings.Contains(string(body), `"60"`)
	})

	// The summary tables in Postgres.
	waitFor("postgres", func() bool {
		payload := fmt.Sprintf(`{"queries":[{"refId":"A","datasource":{"uid":%q},"rawSql":"SELECT sum(members) AS m FROM mm_teams","format":"table"}],"from":"now-1h","to":"now"}`, viewerPGUID)
		resp, err := http.Post(grafana+"/api/ds/query", "application/json", strings.NewReader(payload))
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode == 200 && strings.Contains(string(body), "13")
	})

	for _, uid := range []string{"L1", viewerPyroUID} {
		waitFor(uid+" health", func() bool {
			code, body := get("/api/datasources/uid/" + uid + "/health")
			if code != 200 {
				t.Logf("%s health: %d %s", uid, code, body)
			}
			return code == 200
		})
	}

	// The exported dashboard opens on the run.
	_, body := get("/api/dashboards/uid/mm")
	require.Contains(t, string(body), run.Start.Add(-5*time.Minute).UTC().Format("2006-01-02T15:04"))
	require.NotContains(t, string(body), `"refresh":"5s"`)
}
