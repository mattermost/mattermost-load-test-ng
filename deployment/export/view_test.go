// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/stretchr/testify/require"
)

func TestCompareVersions(t *testing.T) {
	require.Equal(t, 0, compareVersions("2.55.1", "2.55.1"))
	require.Equal(t, -1, compareVersions("2.42.0", "2.55.1"))
	require.Equal(t, 1, compareVersions("3.0.0", "2.55.1"))
	require.Equal(t, 1, compareVersions("2.55.10", "2.55.9"))
	require.Equal(t, -1, compareVersions("10.2.3", "11.0.0"))
	require.Equal(t, 0, compareVersions("11.6.1+security", "11.6.1"))
}

func TestImageVersions(t *testing.T) {
	v := &viewer{manifest: &Manifest{Versions: map[string]string{"prometheus": "2.31.2", "grafana": "v10.2.3", "loki": "3.2.0"}}}
	got := v.imageVersions()
	require.Equal(t, minViewerPrometheus, got["prometheus"], "old Prometheus versions are raised")
	require.Equal(t, "10.2.3", got["grafana"])
	require.Equal(t, "3.2.0", got["loki"])
	require.Equal(t, defaultPyroscopeVersion, got["pyroscope"])

	v.manifest.Versions["prometheus"] = "3.1.0"
	require.Equal(t, "3.1.0", v.imageVersions()["prometheus"])
}

func TestRewriteDashboard(t *testing.T) {
	raw := `{"dashboard":{"id":12,"uid":"abc","version":7,"title":"MM","refresh":"5s","time":{"from":"now-1h","to":"now"},
		"timepicker":{"refresh_intervals":["5s"]},"panels":[{"datasource":{"uid":"P1"}}]},
		"meta":{"folderTitle":"Load tests"}}`
	from := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	d, folder, err := rewriteDashboard([]byte(raw), from, from.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, "Load tests", folder)
	require.NotContains(t, d, "id")
	require.NotContains(t, d, "version")
	require.Equal(t, "", d["refresh"])
	require.Equal(t, map[string]any{"from": "2026-12-01T10:00:00.000Z", "to": "2026-12-01T11:00:00.000Z"}, d["time"])
	require.NotContains(t, d["timepicker"], "refresh_intervals")
	require.Equal(t, "abc", d["uid"])

	_, folder, err = rewriteDashboard([]byte(`{"dashboard":{"uid":"x"},"meta":{"folderTitle":"General"}}`), from, from)
	require.NoError(t, err)
	require.Equal(t, "", folder)

	_, _, err = rewriteDashboard([]byte(`{"meta":{}}`), from, from)
	require.Error(t, err)
}

func TestDashboardWindow(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	m := &Manifest{Runs: []terraform.RunWindow{
		{Start: start.Add(-5 * time.Hour), Stop: start.Add(-4 * time.Hour)},
		{Start: start, Stop: start.Add(time.Hour)},
	}}
	from, to := dashboardWindow(m)
	require.Equal(t, start.Add(-5*time.Minute), from)
	require.Equal(t, start.Add(65*time.Minute), to)

	// A run that was never stopped ends with the lifetime.
	m.Runs[1].Stop = time.Time{}
	m.Lifetime = Window{Start: start.Add(-6 * time.Hour), End: start.Add(2 * time.Hour)}
	_, to = dashboardWindow(m)
	require.Equal(t, start.Add(125*time.Minute), to)

	m.Runs = nil
	from, to = dashboardWindow(m)
	require.Equal(t, m.Lifetime.Start, from)
	require.Equal(t, m.Lifetime.End, to)
}

func TestViewerDatasources(t *testing.T) {
	exported := []grafanaDatasource{
		{UID: "P1", Name: "loadtest-source", Type: "prometheus", IsDefault: true, JSONData: map[string]any{"timeInterval": "5s"}},
		{UID: "L1", Name: "Loki", Type: "loki"},
		{UID: "C1", Name: "CloudWatch", Type: "cloudwatch"},
	}
	ds, uids := viewerDatasources(exported, map[string]bool{CompPrometheus: true, CompLoki: true, CompPyroscope: true}, "11.6.1")
	byUID := map[string]provisionedDatasource{}
	for _, d := range ds {
		byUID[d.UID] = d
	}
	require.Equal(t, "http://prometheus:9090", byUID["P1"].URL)
	require.True(t, byUID["P1"].IsDefault)
	require.Equal(t, "loadtest-source", byUID["P1"].Name)
	require.Equal(t, "http://loki:3100", byUID["L1"].URL)
	require.NotContains(t, byUID, "C1", "datasources the viewer cannot serve are dropped")
	require.Equal(t, "http://pyroscope:4040", byUID[viewerPyroUID].URL, "a missing Pyroscope datasource is added")
	require.Equal(t, "grafana-postgresql-datasource", byUID[viewerPGUID].Type)
	require.Equal(t, "P1", uids["prometheus"])

	// Without Loki data, the Loki datasource is dropped; old Grafana uses the old postgres id.
	ds, _ = viewerDatasources(exported, map[string]bool{CompPrometheus: true}, "10.2.3")
	defaults := 0
	for _, d := range ds {
		require.NotEqual(t, "loki", d.Type)
		if d.IsDefault {
			defaults++
		}
		if d.UID == viewerPGUID {
			require.Equal(t, "postgres", d.Type)
		}
	}
	require.Equal(t, 1, defaults)

	// Nothing exported: a default Prometheus datasource is added.
	ds, uids = viewerDatasources(nil, map[string]bool{CompPrometheus: true}, "11.6.1")
	require.Equal(t, viewerPromUID, uids["prometheus"])
	require.True(t, ds[0].IsDefault)
}

func TestRenderLokiConfig(t *testing.T) {
	exported := map[string]any{
		"auth_enabled": false,
		"common": map[string]any{
			"path_prefix": "/var/lib/loki",
			"ring":        map[string]any{"kvstore": map[string]any{"store": "consul"}},
		},
		"schema_config": map[string]any{"configs": []any{map[string]any{"from": "2020-10-24", "store": "tsdb"}}},
		"ruler":         map[string]any{"alertmanager_url": "http://localhost:9093"},
	}
	m := renderLokiConfig(exported)
	require.NotContains(t, m, "ruler")
	require.Equal(t, "/var/lib/loki", m["common"].(map[string]any)["path_prefix"])
	require.Equal(t, "inmemory", m["common"].(map[string]any)["ring"].(map[string]any)["kvstore"].(map[string]any)["store"])
	require.Equal(t, exported["schema_config"], m["schema_config"])
	require.Equal(t, false, m["pattern_ingester"].(map[string]any)["enabled"])
	require.Equal(t, "0s", m["limits_config"].(map[string]any)["max_query_lookback"])
}

func TestRenderPyroscopeConfig(t *testing.T) {
	m := renderPyroscopeConfig(map[string]any{"pyroscopedb": map[string]any{"data_path": "/var/lib/pyroscope/data"}})
	db := m["pyroscopedb"].(map[string]any)
	require.Equal(t, "/var/lib/pyroscope/data", db["data_path"])
	require.Equal(t, 0, db["min_free_disk_gb"])
}

func TestPGTable(t *testing.T) {
	tb := newPGTable("mm_teams", "source", "label")
	require.NoError(t, tb.addCSV(strings.NewReader("ID,Name,Members,Ratio,Open\na,team-a,10,0.5,true\nb,team-b,,1,false\n"), map[string]string{"source": "export"}))
	require.NoError(t, tb.addCSV(strings.NewReader("id,name,members,extra\nc,team-c,3,x\n"), map[string]string{"source": "run1", "label": "base"}))
	require.Equal(t, []string{"source", "label", "id", "name", "members", "ratio", "open", "extra"}, tb.columns)
	require.Equal(t, []string{"text", "text", "text", "text", "bigint", "double precision", "boolean", "text"}, tb.columnTypes())

	sql := tb.sql()
	require.Contains(t, sql, `CREATE TABLE "mm_teams"`)
	require.Contains(t, sql, `"members" bigint`)
	require.Contains(t, sql, `COPY "mm_teams" FROM '/csv/mm_teams.csv'`)

	file := filepath.Join(t.TempDir(), "t.csv")
	require.NoError(t, tb.writeCSV(file))
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 4)
	require.Equal(t, "export,,a,team-a,10,0.5,true,", lines[1])
	require.Equal(t, "run1,base,c,team-c,3,,,x", lines[3])

	require.Equal(t, "health_pg_stat_user_tables", pgIdent("health/pg_stat_user_tables"))
	require.Equal(t, "c_1abc", pgIdent("1abc"))
}

func TestWritePostgres(t *testing.T) {
	cluster := t.TempDir()
	root := filepath.Join(cluster, "20261201T120000Z")
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	run := terraform.RunWindow{Label: "lt0-base", Start: start}
	files := map[string]string{
		filepath.Join(root, "mattermost", "summary.json"):                              `{"generated_at":"2026-12-01T12:00:00Z","mattermost_version":"10.11.0","totals":{"users_total":10},"estimates":{"posts_rows":100}}`,
		filepath.Join(root, "mattermost", "teams.csv"):                                 "id,name\na,team-a\n",
		filepath.Join(root, "mattermost", "health", "db-1", "pg_settings.csv"):         "name,setting\nwork_mem,4MB\n",
		filepath.Join(cluster, RunsDir, RunDirName(run), "mattermost", "teams.csv"):    "id,name\nb,team-b\n",
		filepath.Join(cluster, RunsDir, RunDirName(run), "mattermost", "summary.json"): `{"totals":{"users_total":5}}`,
		filepath.Join(root, "aws", "pi", "db-ABC", "top_sql.json"):                     `[{"group":"db.sql_tokenized","dimensions":{"db.sql_tokenized.id":"Q1","db.sql_tokenized.statement":"SELECT tr"},"total":2.5}]`,
		filepath.Join(root, "aws", "pi", "db-ABC", "sql_text", "Q1.sql"):               "SELECT true FROM posts",
	}
	for file, content := range files {
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(content), 0o644))
	}
	v := &viewer{root: root, work: filepath.Join(root, viewerDir), manifest: &Manifest{
		Runs:      []terraform.RunWindow{run},
		Resources: Resources{DBInstances: []DBInstance{{Identifier: "db-1", DBIResourceID: "db-ABC"}}},
	}}
	require.NoError(t, v.writePostgres())

	script, err := os.ReadFile(filepath.Join(v.work, "postgres", "init", "01-load.sql"))
	require.NoError(t, err)
	for _, table := range []string{"mm_teams", "mm_summary", "mm_sources", "mm_health_pg_settings", "pi_top_sql"} {
		require.Contains(t, string(script), `CREATE TABLE "`+table+`"`)
	}
	teams, err := os.ReadFile(filepath.Join(v.work, "postgres", "csv", "mm_teams.csv"))
	require.NoError(t, err)
	require.Contains(t, string(teams), "export,,a,team-a")
	require.Contains(t, string(teams), RunDirName(run)+",lt0-base,b,team-b")
	health, err := os.ReadFile(filepath.Join(v.work, "postgres", "csv", "mm_health_pg_settings.csv"))
	require.NoError(t, err)
	require.Contains(t, string(health), "db_instance")
	require.Contains(t, string(health), "db-1")
	pi, err := os.ReadFile(filepath.Join(v.work, "postgres", "csv", "pi_top_sql.csv"))
	require.NoError(t, err)
	require.Contains(t, string(pi), "SELECT true FROM posts")
	require.Contains(t, string(pi), "db-1")
}

func TestBundledDashboards(t *testing.T) {
	from := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, d := range []map[string]any{
		awsDashboard("P1", &Manifest{}, from, from.Add(time.Hour)),
		mattermostDashboard(viewerPGUID, "grafana-postgresql-datasource", from, from.Add(time.Hour)),
	} {
		data, err := json.Marshal(d)
		require.NoError(t, err)
		require.NotEmpty(t, d["panels"])
		require.NotContains(t, string(data), `"refresh":"5s"`)
		// Panels never overlap and fit the grid.
		type rect struct{ x, y, w, h int }
		var rects []rect
		for _, p := range d["panels"].([]any) {
			g := p.(map[string]any)["gridPos"].(map[string]int)
			r := rect{g["x"], g["y"], g["w"], g["h"]}
			require.LessOrEqual(t, r.x+r.w, 24)
			for _, o := range rects {
				overlap := r.x < o.x+o.w && o.x < r.x+r.w && r.y < o.y+o.h && o.y < r.y+r.h
				require.False(t, overlap, "%v overlaps %v", r, o)
			}
			rects = append(rects, r)
		}
	}
}

func TestReadYAMLMapKeepsDates(t *testing.T) {
	file := filepath.Join(t.TempDir(), "loki.yml")
	require.NoError(t, os.WriteFile(file, []byte(terraform.LokiConfig), 0o644))
	m, err := readYAMLMap(file)
	require.NoError(t, err)
	out := filepath.Join(t.TempDir(), "out.yml")
	require.NoError(t, writeYAML(out, renderLokiConfig(m)))
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "from: \"2020-10-24\"")
	require.NotContains(t, string(data), "T00:00:00Z")
}

func TestFolderDirName(t *testing.T) {
	require.Equal(t, "Load test export", folderDirName("Load test export"))
	require.Equal(t, "a-b", folderDirName("a/b"))
	require.Equal(t, "_", folderDirName(".."))
}

func TestViewerRebuildsChangedData(t *testing.T) {
	root := t.TempDir()
	v := &viewer{root: root, work: filepath.Join(root, viewerDir)}
	archive := filepath.Join(root, CompLoki+".tar.zst")
	writeTarZst(t, archive, map[string]string{"chunks/a": "first"})
	csvDir := filepath.Join(v.work, "postgres", "csv")
	require.NoError(t, os.MkdirAll(csvDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(csvDir, "mm_x.csv"), []byte("a\n1\n"), 0o644))

	stale, err := v.staleData()
	require.NoError(t, err)
	require.Equal(t, viewerDataComps, stale, "nothing is built on the first run")

	ctx := context.Background()
	for _, comp := range []string{CompLoki, CompPyroscope, "postgres"} {
		require.NoError(t, v.rebuildData(ctx, comp))
	}
	stale, err = v.staleData()
	require.NoError(t, err)
	require.Equal(t, []string{CompPrometheus}, stale)
	data, err := os.ReadFile(filepath.Join(v.work, "data", CompLoki, "chunks", "a"))
	require.NoError(t, err)
	require.Equal(t, "first", string(data))

	// A new archive replaces the old data instead of being skipped.
	writeTarZst(t, archive, map[string]string{"chunks/b": "second, longer"})
	// The Postgres database is reset when the CSV files change.
	pgFile := filepath.Join(v.work, "data", "postgres", "PG_VERSION")
	require.NoError(t, os.WriteFile(pgFile, []byte("16"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(csvDir, "mm_x.csv"), []byte("a\n2\n"), 0o644))

	stale, err = v.staleData()
	require.NoError(t, err)
	require.Equal(t, []string{CompPrometheus, CompLoki, "postgres"}, stale)
	require.NoError(t, v.rebuildData(ctx, CompLoki))
	require.NoError(t, v.rebuildData(ctx, "postgres"))
	require.NoFileExists(t, filepath.Join(v.work, "data", CompLoki, "chunks", "a"))
	require.FileExists(t, filepath.Join(v.work, "data", CompLoki, "chunks", "b"))
	require.NoFileExists(t, pgFile)
}

func TestViewerChoosePort(t *testing.T) {
	ctx := context.Background()
	v := &viewer{work: t.TempDir(), project: "ltview-test"}
	occupy := func(port int) {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		require.NoError(t, err)
		t.Cleanup(func() { l.Close() })
	}

	first, err := v.choosePort(ctx, 0)
	require.NoError(t, err)
	require.GreaterOrEqual(t, first, DefaultViewerPort)
	require.NotEqual(t, 3000, first)

	// A busy port is skipped.
	occupy(first)
	next, err := v.choosePort(ctx, 0)
	require.NoError(t, err)
	require.Greater(t, next, first)

	// An explicit port in use by something else is refused.
	_, err = v.choosePort(ctx, first)
	require.ErrorContains(t, err, "already in use")

	// The port of the previous run is reused while free.
	require.NoError(t, os.WriteFile(filepath.Join(v.work, viewerPortFile), []byte(strconv.Itoa(next)+"\n"), 0o644))
	got, err := v.choosePort(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, next, got)

	// While the viewer runs on first (busy), it keeps that port and may be
	// asked for it, but not for another busy port.
	got, err = v.pickPort(0, first)
	require.NoError(t, err)
	require.Equal(t, first, got)
	got, err = v.pickPort(first, first)
	require.NoError(t, err)
	require.Equal(t, first, got)
	occupy(next)
	_, err = v.pickPort(next, first)
	require.ErrorContains(t, err, "already in use")
}

func TestParsePublishedPort(t *testing.T) {
	require.Equal(t, 23000, parsePublishedPort("127.0.0.1:23000\n"))
	require.Equal(t, 23001, parsePublishedPort("0.0.0.0:23001\n[::]:23001\n"))
	require.Equal(t, 0, parsePublishedPort(":0\n"))
	require.Equal(t, 0, parsePublishedPort(""))
}

func TestViewerSubnet(t *testing.T) {
	require.Equal(t, "198.18.0.0/24", viewerSubnet(0))
	require.NotEqual(t, viewerSubnet(DefaultViewerPort), viewerSubnet(DefaultViewerPort+1))
	require.Equal(t, "198.18.1.2", viewerSubnetHost(255))
}

func TestWaitGrafana(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/health", r.URL.Path)
	}))
	require.NoError(t, waitGrafana(context.Background(), srv.URL, 5*time.Second))
	srv.Close()
	require.Error(t, waitGrafana(context.Background(), srv.URL, 2*time.Second))
}

func TestComposeEscape(t *testing.T) {
	require.Equal(t, `/home/a b/x`, composeEscape(`/home/a b/x`))
	require.Equal(t, `/tmp/a\"b$$c\\d`, composeEscape(`/tmp/a"b$c\d`))
}

func TestExportParentPrefix(t *testing.T) {
	require.Equal(t, "", exportParentPrefix("c0/id1", "c0", "id1"))
	require.Equal(t, "p", exportParentPrefix("p/c0/id1", "c0", "id1"))
	require.Equal(t, "a/b", exportParentPrefix("a/b/c0/id1/", "c0", "id1"))
}

func TestResultSkippedUnavailable(t *testing.T) {
	require.False(t, (&Result{}).skippedUnavailable())
	require.False(t, (&Result{Skipped: map[string]string{"aws-pi": "Performance Insights is disabled"}}).skippedUnavailable())
	require.True(t, (&Result{Skipped: map[string]string{"loki": noSSHAgentReason}}).skippedUnavailable())
	require.True(t, (&Result{Skipped: map[string]string{"loki": skippedByUser}}).skippedUnavailable())
}
