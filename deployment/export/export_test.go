// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"archive/tar"
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/stretchr/testify/require"
)

func TestToSnakeAndMetricName(t *testing.T) {
	for in, want := range map[string]string{
		"CPUUtilization":      "cpu_utilization",
		"ReadIOPS":            "read_iops",
		"DBLoad":              "db_load",
		"FreeableMemory":      "freeable_memory",
		"AuroraReplicaLag":    "aurora_replica_lag",
		"BufferCacheHitRatio": "buffer_cache_hit_ratio",
		"already_snake":       "already_snake",
	} {
		require.Equal(t, want, toSnake(in), in)
	}
	require.Equal(t, "cloudwatch_rds_cpu_utilization_average", metricName("cloudwatch", "rds", "CPUUtilization", "Average"))
	require.Equal(t, "pi_db_load_avg", metricName("pi", "db.load.avg"))
	require.Equal(t, "pi_os_cpu_utilization_user_avg", metricName("pi", "os.cpuUtilization.user.avg"))
	require.Equal(t, "m_1x", metricName("1x"))
	require.Equal(t, "db_wait_event_name", labelName("db.wait_event.name"))
	require.Equal(t, "dim_db_instance_identifier", labelName("dim_DBInstanceIdentifier"))
}

func TestMetricSetOpenMetrics(t *testing.T) {
	set := newMetricSet()
	t0 := time.Unix(1700000000, 0)
	set.add("b_metric", map[string]string{"name": `x"y`, "empty": ""}, t0.Add(time.Minute), 2)
	set.add("b_metric", map[string]string{"name": `x"y`}, t0, 1)
	set.add("b_metric", map[string]string{"name": `x"y`}, t0, 1.5) // duplicate timestamp
	set.add("a_metric", map[string]string{"Role": "db"}, t0, 0.25)
	set.add("a_metric", nil, t0, math.NaN())
	require.False(t, set.empty())

	var buf bytes.Buffer
	require.NoError(t, set.writeTo(&buf))
	want := `# TYPE a_metric gauge
a_metric{role="db"} 0.25 1700000000.000
# TYPE b_metric gauge
b_metric{name="x\"y"} 1 1700000000.000
b_metric{name="x\"y"} 2 1700000060.000
# EOF
`
	require.Equal(t, want, buf.String())
}

func TestExpandComponents(t *testing.T) {
	got, err := expandComponents([]string{"aws", " grafana "})
	require.NoError(t, err)
	require.Contains(t, got, CompAWSPI)
	require.Contains(t, got, CompAWSCloudWatch)
	require.Contains(t, got, CompGrafana)
	require.NotContains(t, got, CompPrometheus)

	got, err = expandComponents([]string{"metrics-node"})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{CompPrometheus, CompLoki, CompPyroscope}, got)

	_, err = expandComponents([]string{"nope"})
	require.Error(t, err)
}

func TestValidateDestinations(t *testing.T) {
	cfg := &deployment.Config{}
	cfg.ExternalBucketSettings.AmazonS3Bucket = "filestore"
	out := &terraform.Output{}
	out.S3Bucket.Id = "deployment-bucket"

	require.Error(t, ValidateDestinations(cfg, out, "", ""))
	require.NoError(t, ValidateDestinations(cfg, out, "./out", ""))
	require.NoError(t, ValidateDestinations(cfg, out, "", "results"))
	require.Error(t, ValidateDestinations(cfg, out, "", "deployment-bucket"))
	require.Error(t, ValidateDestinations(cfg, out, "./out", "filestore"))
}

func TestMetricsNodeConfigParsing(t *testing.T) {
	require.Equal(t, "/tmp/loki", lokiPathPrefix(""))
	require.Equal(t, "/tmp/loki", lokiPathPrefix("not: [valid"))
	require.Equal(t, "/var/lib/loki", lokiPathPrefix("common:\n  path_prefix: /var/lib/loki\n"))

	require.Equal(t, terraform.PyroscopeDataDir, pyroscopeDataRoot(""))
	require.Equal(t, terraform.PyroscopeDataDir, pyroscopeDataRoot("pyroscopedb:\n  data_path: /var/lib/pyroscope/data\n"))
	require.Equal(t, terraform.PyroscopeDataDir, pyroscopeDataRoot("pyroscopedb:\n  data_path: ./data\n"))
	require.Equal(t, "/data", pyroscopeDataRoot("pyroscopedb:\n  data_path: /data/pyroscope\n"))
}

func TestCollectPlan(t *testing.T) {
	expand := func(s string) string { return strings.ReplaceAll(s, "{{.Username}}", "ubuntu") }
	for _, inst := range []string{"app0", "agent0", "proxy0"} {
		items := CollectPlan(inst, expand)
		require.NotEmpty(t, items, inst)
		for _, it := range items {
			require.Equal(t, inst, it.Instance)
			require.NotContains(t, it.Src, "{{", it.Src)
		}
	}
}

func TestSanitizeMattermostConfig(t *testing.T) {
	in := []byte(`{"SqlSettings":{"DataSource":"postgres://u:p@h/db","DataSourceReplicas":["postgres://u:p@r/db"]},"FileSettings":{"AmazonS3SecretAccessKey":"secret"}}`)
	out, err := SanitizeMattermostConfig(in)
	require.NoError(t, err)
	require.NotContains(t, string(out), "u:p@")
	require.NotContains(t, string(out), `"secret"`)
}

func TestRunDirName(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 2, 3, 0, time.FixedZone("x", 3600))
	require.Equal(t, "20261201T090203Z-lt0-base", RunDirName(terraform.RunWindow{Label: "lt0-base", Start: start}))
	require.Equal(t, "20261201T090203Z-run", RunDirName(terraform.RunWindow{Start: start}))
	require.Equal(t, "20261201T090203Z-a_b", RunDirName(terraform.RunWindow{Label: "a/b", Start: start}))
}

func TestMattermostDBEngine(t *testing.T) {
	cfg := &deployment.Config{}
	cfg.TerraformDBSettings.InstanceCount = 1
	cfg.TerraformDBSettings.InstanceEngine = "aurora-postgresql"
	require.Equal(t, "postgres", mattermostDBEngine(cfg))
	cfg.TerraformDBSettings.InstanceEngine = "aurora-mysql"
	require.Equal(t, "mysql", mattermostDBEngine(cfg))
	cfg.TerraformDBSettings.InstanceCount = 0
	cfg.ExternalDBSettings.DataSource = "postgres://x"
	cfg.ExternalDBSettings.DriverName = "postgres"
	require.Equal(t, "postgres", mattermostDBEngine(cfg))
}

func TestFormatValue(t *testing.T) {
	require.Equal(t, "", formatValue(nil))
	require.Equal(t, "abc", formatValue([]byte("abc")))
	require.Equal(t, "42", formatValue(int64(42)))
	require.Equal(t, "0.5", formatValue(0.5))
	require.Equal(t, "true", formatValue(true))
	require.Equal(t, "2026-12-01T00:00:00Z", formatValue(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
	require.Equal(t, int64(7), normalizeValue([]byte("7")))
	require.Equal(t, "x", normalizeValue([]byte("x")))
}

func writeTarZst(t *testing.T, file string, entries map[string]string, extra ...*tar.Header) {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	require.NoError(t, err)
	tw := tar.NewWriter(zw)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}))
	for name, content := range entries {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}))
		_, err := tw.Write([]byte(content))
		require.NoError(t, err)
	}
	for _, h := range extra {
		require.NoError(t, tw.WriteHeader(h))
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(file, buf.Bytes(), 0o644))
}

func TestExtractTarZst(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.tar.zst")
	writeTarZst(t, archive, map[string]string{"./wal/00000001": "wal", "01ABC/meta.json": "{}"},
		&tar.Header{Name: "./link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})

	dst := filepath.Join(dir, "out")
	require.NoError(t, extractTarZst(archive, dst))
	data, err := os.ReadFile(filepath.Join(dst, "wal", "00000001"))
	require.NoError(t, err)
	require.Equal(t, "wal", string(data))
	require.FileExists(t, filepath.Join(dst, "01ABC", "meta.json"))
	_, err = os.Lstat(filepath.Join(dst, "link"))
	require.True(t, os.IsNotExist(err), "symlinks are not extracted")

	evil := filepath.Join(dir, "evil.tar.zst")
	writeTarZst(t, evil, map[string]string{"../escape": "x"})
	require.Error(t, extractTarZst(evil, filepath.Join(dir, "out2")))
	require.NoFileExists(t, filepath.Join(dir, "escape"))
}

func TestGuardScriptsSyntax(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	for name, script := range map[string]string{"guard": guardScript, "post": guardPostScript} {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s: %s", name, out)
	}
}
