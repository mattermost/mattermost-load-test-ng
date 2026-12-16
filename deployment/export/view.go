// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/klauspost/compress/zstd"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
	"gopkg.in/yaml.v3"
)

// Default image versions, used when the manifest does not record one.
const (
	defaultGrafanaVersion   = "11.6.1"
	defaultLokiVersion      = "3.2.0"
	defaultPyroscopeVersion = "1.7.1"
	// minViewerPrometheus is the oldest Prometheus the viewer runs: it reads
	// every 2.x TSDB and merges overlapping (backfilled) blocks by default.
	minViewerPrometheus = "2.55.1"
	viewerPostgresImage = "postgres:16"

	viewerDir      = "viewer"
	viewerPGDB     = "mattermost_summary"
	viewerPGPass   = "viewer"
	viewerPromUID  = "prometheus"
	viewerLokiUID  = "loki"
	viewerPyroUID  = "pyroscope"
	viewerPGUID    = "lt-export-mattermost"
	viewerFolderLT = "Load test export"
)

// ViewOptions configures the viewer.
type ViewOptions struct {
	// Source is an export root: a local directory or an s3:// URL.
	Source string
	// Port is the host port of Grafana (bound to 127.0.0.1). If 0, the port
	// of the previous run is reused, else the first free port from
	// DefaultViewerPort. The other services publish no host port.
	Port int
	// Down stops the viewer instead of starting it.
	Down bool
	// CacheDir is where S3 exports are downloaded. Defaults to the user's
	// cache directory.
	CacheDir string
	// AWS is used to download S3 exports. If nil, the default AWS config is
	// loaded.
	AWS *aws.Config
}

// viewer holds the state of one viewer run.
type viewer struct {
	root     string
	work     string
	manifest *Manifest
	uid, gid int
	project  string
	versions map[string]string
}

// View starts (or stops) a local docker compose stack to browse an export.
// It returns the Grafana URL.
func View(ctx context.Context, opts ViewOptions) (string, error) {
	root := opts.Source
	if strings.HasPrefix(root, "s3://") {
		var err error
		if opts.Down {
			// Only the local copy is needed to stop the viewer.
			root, err = cachedExportRoot(opts)
		} else {
			root, err = downloadExport(ctx, opts)
		}
		if err != nil {
			return "", err
		}
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(root, ManifestName))
	if err != nil {
		return "", fmt.Errorf("%s is not an export (no %s): %w", root, ManifestName, err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return "", fmt.Errorf("invalid manifest: %w", err)
	}

	sum := sha256.Sum256([]byte(root))
	v := &viewer{
		root:     root,
		work:     filepath.Join(root, viewerDir),
		manifest: &m,
		uid:      os.Getuid(),
		gid:      os.Getgid(),
		project:  "ltview-" + hex.EncodeToString(sum[:])[:10],
	}
	if v.uid < 0 {
		// Windows.
		v.uid, v.gid = 0, 0
	}
	v.versions = v.imageVersions()

	if err := checkDocker(ctx); err != nil {
		return "", err
	}

	if opts.Down {
		return "", v.compose(ctx, "down")
	}

	port, err := v.choosePort(ctx, opts.Port)
	if err != nil {
		return "", err
	}
	if err := v.prepare(ctx, port); err != nil {
		return "", err
	}
	if err := v.compose(ctx, "up", "-d", "--remove-orphans"); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(v.work, viewerPortFile), []byte(strconv.Itoa(port)+"\n"), 0o644); err != nil {
		mlog.Warn("failed to save the viewer port", mlog.Err(err))
	}
	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	if err := waitGrafana(ctx, url, grafanaProbeTimeout); err != nil && ctx.Err() == nil {
		mlog.Warn("Grafana is running but did not answer on "+url+": the host may be routing the viewer's Docker network "+viewerSubnet(port)+
			" elsewhere (for example a VPN or Tailscale accepting subnet routes: check `ip route get "+viewerSubnetHost(port)+"`)", mlog.Err(err))
	}
	return url, nil
}

// grafanaProbeTimeout is how long the viewer waits for Grafana to answer
// before warning that it is unreachable.
const grafanaProbeTimeout = 60 * time.Second

// viewerSubnet returns the subnet of the viewer's Docker network. Docker would
// pick one from 172.16.0.0/12, which VPNs and Tailscale subnet routes often
// claim, making the published port unreachable from the host. Instead it is
// taken from 198.18.0.0/15 (reserved for benchmarking, rarely routed), one /24
// per port: concurrent viewers always have different ports.
func viewerSubnet(port int) string {
	return fmt.Sprintf("198.18.%d.0/24", port%254)
}

// viewerSubnetHost returns an address of viewerSubnet, to diagnose its routing.
func viewerSubnetHost(port int) string {
	return fmt.Sprintf("198.18.%d.2", port%254)
}

// waitGrafana polls Grafana's health endpoint until it answers or the timeout
// expires.
func waitGrafana(ctx context.Context, url string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Timeout: 3 * time.Second}
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/health", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("unexpected status %d", resp.StatusCode)
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(time.Second):
		}
	}
}

// DefaultViewerPort is where the viewer looks for a free Grafana port: away
// from the standard ports (Grafana's 3000...) of services likely running on
// the same machine, and below the Linux ephemeral port range.
const DefaultViewerPort = 23000

const (
	viewerPortFile  = ".port"
	viewerPortRange = 100
)

// choosePort returns the host port for Grafana: the requested one, else the
// one of the running viewer or of the previous run if still free, else the
// first free port from DefaultViewerPort.
func (v *viewer) choosePort(ctx context.Context, requested int) (int, error) {
	return v.pickPort(requested, v.publishedPort(ctx))
}

// pickPort is choosePort given the port the running viewer publishes (0 when
// it is not running). Only that port may be busy: anything else holding the
// requested port would make the startup fail after the viewer was stopped.
func (v *viewer) pickPort(requested, current int) (int, error) {
	if requested != 0 {
		if requested != current && !portFree(requested) {
			return 0, fmt.Errorf("port %d is already in use: pick another one with --port", requested)
		}
		return requested, nil
	}
	if current != 0 {
		return current, nil
	}
	if data, err := os.ReadFile(filepath.Join(v.work, viewerPortFile)); err == nil {
		if saved, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && saved > 0 && portFree(saved) {
			return saved, nil
		}
	}
	for p := DefaultViewerPort; p < DefaultViewerPort+viewerPortRange; p++ {
		if portFree(p) {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free port in %d-%d: pick one with --port", DefaultViewerPort, DefaultViewerPort+viewerPortRange-1)
}

// portFree reports whether nothing listens on the local port.
func portFree(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// publishedPort returns the host port that the running Grafana container of
// this viewer publishes, or 0 when it is not running.
func (v *viewer) publishedPort(ctx context.Context) int {
	file := filepath.Join(v.work, "docker-compose.yml")
	if _, err := os.Stat(file); err != nil {
		return 0
	}
	// 3000 is Grafana's port in the container (see the compose template).
	out, err := exec.CommandContext(ctx, "docker", "compose", "-p", v.project, "-f", file, "port", "grafana", "3000").Output()
	if err != nil {
		return 0
	}
	return parsePublishedPort(string(out))
}

// parsePublishedPort parses the output of `docker compose port` (e.g.
// "127.0.0.1:23000"), returning 0 when it has no port.
func parsePublishedPort(out string) int {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	_, p, err := net.SplitHostPort(strings.TrimSpace(line))
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(p)
	if err != nil || port < 0 {
		return 0
	}
	return port
}

func checkDocker(ctx context.Context) error {
	if out, err := exec.CommandContext(ctx, "docker", "compose", "version").CombinedOutput(); err != nil {
		return fmt.Errorf("docker compose is required to view exports: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (v *viewer) compose(ctx context.Context, args ...string) error {
	full := append([]string{"compose", "-p", v.project, "-f", filepath.Join(v.work, "docker-compose.yml")}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker %s failed: %w", strings.Join(full, " "), err)
	}
	return nil
}

// imageVersions returns the image versions to run: the exported ones, so the
// data and dashboards are read by the same versions that wrote them.
func (v *viewer) imageVersions() map[string]string {
	get := func(k, def string) string {
		if s := strings.TrimPrefix(v.manifest.Versions[k], "v"); s != "" {
			return s
		}
		return def
	}
	prom := get("prometheus", minViewerPrometheus)
	if compareVersions(prom, minViewerPrometheus) < 0 {
		prom = minViewerPrometheus
	}
	return map[string]string{
		"prometheus": prom,
		"grafana":    get("grafana", defaultGrafanaVersion),
		"loki":       get("loki", defaultLokiVersion),
		"pyroscope":  get("pyroscope", defaultPyroscopeVersion),
	}
}

// compareVersions compares dotted numeric versions.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var na, nb int
		if i < len(pa) {
			na, _ = strconv.Atoi(strings.TrimFunc(pa[i], func(r rune) bool { return r < '0' || r > '9' }))
		}
		if i < len(pb) {
			nb, _ = strconv.Atoi(strings.TrimFunc(pb[i], func(r rune) bool { return r < '0' || r > '9' }))
		}
		if na != nb {
			if na < nb {
				return -1
			}
			return 1
		}
	}
	return 0
}

func (v *viewer) has(name string) bool {
	_, err := os.Stat(filepath.Join(v.root, name))
	return err == nil
}

func (v *viewer) mkdir(elems ...string) (string, error) {
	dir := filepath.Join(append([]string{v.work}, elems...)...)
	return dir, os.MkdirAll(dir, 0o755)
}

// viewerDataComps are the data dirs the viewer builds from the export. Each is
// rebuilt from scratch when its inputs change.
var viewerDataComps = []string{CompPrometheus, CompLoki, CompPyroscope, "postgres"}

// prepare extracts the data and renders the configuration of the stack.
func (v *viewer) prepare(ctx context.Context, port int) error {
	if _, err := v.mkdir(); err != nil {
		return err
	}
	services := map[string]bool{CompPrometheus: true, "postgres": true}
	for _, comp := range []string{CompLoki, CompPyroscope} {
		services[comp] = v.has(comp + ".tar.zst")
	}

	// The Postgres inputs are rendered first: their content decides whether
	// the database is rebuilt.
	if err := v.writePostgres(); err != nil {
		return err
	}
	stale, err := v.staleData()
	if err != nil {
		return err
	}
	if len(stale) > 0 {
		if _, err := os.Stat(filepath.Join(v.work, "docker-compose.yml")); err == nil {
			// Data dirs are replaced under the containers: stop them first.
			mlog.Info("Stopping the viewer to load the changed export data", mlog.Array("data", stale))
			if err := v.compose(ctx, "down"); err != nil {
				return err
			}
		}
	}
	for _, comp := range stale {
		if err := v.rebuildData(ctx, comp); err != nil {
			return err
		}
	}

	if err := v.writePrometheusConfig(); err != nil {
		return err
	}
	if services[CompLoki] {
		if err := v.writeLokiConfig(); err != nil {
			return err
		}
	}
	if services[CompPyroscope] {
		if err := v.writePyroscopeConfig(); err != nil {
			return err
		}
	}
	if _, err := v.mkdir("data", "grafana"); err != nil {
		return err
	}
	if err := v.writeGrafana(services); err != nil {
		return err
	}
	return v.writeCompose(services, port)
}

func (v *viewer) stateFile(comp string) string {
	return filepath.Join(v.work, ".state-"+comp)
}

// inputState fingerprints the files a data dir is built from, so a data dir
// is rebuilt when the export changes after a first view (a resumed export, or
// a newer one downloaded into the same cache).
func (v *viewer) inputState(comp string) (string, error) {
	h := sha256.New()
	stat := func(file string) {
		fi, err := os.Stat(file)
		if err != nil {
			fmt.Fprintf(h, "%s missing\n", filepath.Base(file))
			return
		}
		fmt.Fprintf(h, "%s %d %d\n", filepath.Base(file), fi.Size(), fi.ModTime().UnixNano())
	}
	switch comp {
	case CompPrometheus:
		stat(filepath.Join(v.root, comp+".tar.zst"))
		matches, _ := filepath.Glob(filepath.Join(v.root, "aws", "openmetrics", "*.txt.zst"))
		sort.Strings(matches)
		for _, m := range matches {
			stat(m)
		}
	case CompLoki, CompPyroscope:
		stat(filepath.Join(v.root, comp+".tar.zst"))
	case "postgres":
		// The rendered init script and CSV files, by content.
		for _, dir := range []string{"init", "csv"} {
			matches, _ := filepath.Glob(filepath.Join(v.work, "postgres", dir, "*"))
			sort.Strings(matches)
			for _, m := range matches {
				data, err := os.ReadFile(m)
				if err != nil {
					return "", err
				}
				fmt.Fprintf(h, "%s/%s %d\n", dir, filepath.Base(m), len(data))
				h.Write(data)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// staleData returns the data dirs whose inputs changed since they were built.
func (v *viewer) staleData() ([]string, error) {
	var stale []string
	for _, comp := range viewerDataComps {
		want, err := v.inputState(comp)
		if err != nil {
			return nil, err
		}
		got, err := os.ReadFile(v.stateFile(comp))
		if err != nil || strings.TrimSpace(string(got)) != want {
			stale = append(stale, comp)
		}
	}
	return stale, nil
}

// rebuildData empties the data dir of comp and loads it again from the export.
// Its state is recorded only once it is complete, so an interrupted rebuild is
// done again on the next run.
func (v *viewer) rebuildData(ctx context.Context, comp string) error {
	_ = os.Remove(v.stateFile(comp))
	dst := filepath.Join(v.work, "data", comp)
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("failed to reset %s: %w", dst, err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	state, err := v.inputState(comp)
	if err != nil {
		return err
	}
	if archive := comp + ".tar.zst"; comp != "postgres" && v.has(archive) {
		mlog.Info("Extracting archive", mlog.String("archive", archive))
		if err := extractTarZst(filepath.Join(v.root, archive), dst); err != nil {
			return fmt.Errorf("failed to extract %s: %w", archive, err)
		}
	}
	if comp == CompPrometheus {
		if err := v.backfill(ctx); err != nil {
			return err
		}
	}
	// The Postgres dir is left empty: the container loads the init script
	// into it on start.
	return os.WriteFile(v.stateFile(comp), []byte(state+"\n"), 0o644)
}

// extractTarZst extracts a .tar.zst archive into dst. Only regular files and
// directories are extracted; entries escaping dst are rejected.
func extractTarZst(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := zstd.NewReader(f)
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name == "." || name == "" {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("invalid path in archive: %q", hdr.Name)
		}
		target := filepath.Join(dst, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			_ = os.Chtimes(target, hdr.ModTime, hdr.ModTime)
		default:
			mlog.Debug("skipping archive entry", mlog.String("name", hdr.Name))
		}
	}
}

// backfill imports the AWS OpenMetrics files into the Prometheus data dir with
// promtool. It runs as part of rebuilding that dir.
func (v *viewer) backfill(ctx context.Context) error {
	matches, _ := filepath.Glob(filepath.Join(v.root, "aws", "openmetrics", "*.txt.zst"))
	if len(matches) == 0 {
		return nil
	}
	sort.Strings(matches)
	omDir, err := v.mkdir("openmetrics")
	if err != nil {
		return err
	}
	promData := filepath.Join(v.work, "data", CompPrometheus)
	for _, src := range matches {
		base := strings.TrimSuffix(filepath.Base(src), ".zst")
		txt := filepath.Join(omDir, base)
		if err := decompressZstdFile(src, txt); err != nil {
			return fmt.Errorf("failed to decompress %s: %w", src, err)
		}
		mlog.Info("Backfilling AWS metrics into Prometheus", mlog.String("file", base))
		args := []string{"run", "--rm",
			"--user", fmt.Sprintf("%d:%d", v.uid, v.gid),
			"--entrypoint", "promtool",
			"-v", promData + ":/prometheus",
			"-v", omDir + ":/om:ro",
			"prom/prometheus:v" + v.versions["prometheus"],
			"tsdb", "create-blocks-from", "openmetrics", "/om/" + base, "/prometheus",
		}
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err := cmd.Run()
		_ = os.Remove(txt)
		if err != nil {
			return fmt.Errorf("promtool backfill of %s failed: %w", base, err)
		}
	}
	return nil
}

func decompressZstdFile(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := zstd.NewReader(f)
	if err != nil {
		return err
	}
	defer zr.Close()
	return writeLocalFile(dst, zr)
}

func (v *viewer) writePrometheusConfig() error {
	dir, err := v.mkdir("config")
	if err != nil {
		return err
	}
	// No scrape targets: the stack only serves the exported data.
	cfg := "global:\n  scrape_interval: 1h\n  evaluation_interval: 1h\nscrape_configs: []\n"
	return os.WriteFile(filepath.Join(dir, "prometheus.yml"), []byte(cfg), 0o644)
}

// dataDir returns the exported data directory of a component on the metrics
// instance; the viewer mounts the data at the same path so the exported
// configuration's paths stay valid.
func (v *viewer) dataDir(comp, def string) string {
	if d := v.manifest.DataDirs[comp]; d != "" {
		return d
	}
	return def
}

func readYAMLMap(file string) (map[string]any, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return normalizeYAML(m).(map[string]any), nil
}

// normalizeYAML turns the timestamps yaml.v3 decodes from unquoted dates (such
// as Loki's schema "from: 2020-10-24") back into the strings they were, so the
// config is written back unchanged.
func normalizeYAML(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeYAML(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeYAML(val)
		}
		return t
	case time.Time:
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 {
			return t.Format("2006-01-02")
		}
		return t.Format(time.RFC3339Nano)
	default:
		return v
	}
}

// setYAML sets a nested key, creating maps as needed.
func setYAML(m map[string]any, value any, keys ...string) {
	cur := m
	for _, k := range keys[:len(keys)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[k] = next
		}
		cur = next
	}
	cur[keys[len(keys)-1]] = value
}

func writeYAML(file string, m map[string]any) error {
	data, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o644)
}

// renderLokiConfig derives the viewer's Loki config from the exported one,
// keeping storage paths and the schema, and turning off everything that
// would ingest, alert or delete.
func renderLokiConfig(exported map[string]any) map[string]any {
	m := exported
	if m == nil {
		m = map[string]any{}
	}
	delete(m, "ruler")
	setYAML(m, false, "auth_enabled")
	setYAML(m, 3100, "server", "http_listen_port")
	setYAML(m, 9096, "server", "grpc_listen_port")
	setYAML(m, "warn", "server", "log_level")
	setYAML(m, "127.0.0.1", "common", "instance_addr")
	setYAML(m, "inmemory", "common", "ring", "kvstore", "store")
	setYAML(m, 1, "common", "replication_factor")
	setYAML(m, false, "pattern_ingester", "enabled")
	setYAML(m, false, "analytics", "reporting_enabled")
	setYAML(m, false, "compactor", "retention_enabled")
	setYAML(m, "0s", "limits_config", "retention_period")
	setYAML(m, "0s", "limits_config", "max_query_lookback")
	setYAML(m, "0s", "limits_config", "max_query_length")
	return m
}

func (v *viewer) writeLokiConfig() error {
	exported, err := readYAMLMap(filepath.Join(v.root, "configs", "loki.yml"))
	if err != nil {
		return fmt.Errorf("the export has a Loki archive but no usable configs/loki.yml: %w", err)
	}
	return writeYAML(filepath.Join(v.work, "config", "loki.yml"), renderLokiConfig(exported))
}

// renderPyroscopeConfig derives the viewer's Pyroscope config from the exported
// one, turning off disk-based retention.
func renderPyroscopeConfig(exported map[string]any) map[string]any {
	m := exported
	if m == nil {
		m = map[string]any{}
	}
	setYAML(m, 4040, "server", "http_listen_port")
	setYAML(m, false, "analytics", "reporting_enabled")
	setYAML(m, 0, "pyroscopedb", "min_free_disk_gb")
	setYAML(m, 0.0, "pyroscopedb", "min_disk_available_percentage")
	return m
}

func (v *viewer) writePyroscopeConfig() error {
	exported, err := readYAMLMap(filepath.Join(v.root, "configs", "pyroscope.yml"))
	if err != nil {
		exported = map[string]any{}
	}
	return writeYAML(filepath.Join(v.work, "config", "pyroscope.yml"), renderPyroscopeConfig(exported))
}

const composeTemplate = `# Generated by ltctl results view. Do not edit: it is rewritten on every run.
name: {{.Project}}
networks:
  default:
    ipam:
      config:
        - subnet: {{.Subnet}}
services:
  prometheus:
    image: prom/prometheus:v{{.Versions.prometheus}}
    user: "{{.User}}"
    command:
      - --config.file=/etc/prometheus/prometheus.yml
      - --storage.tsdb.path=/prometheus
      - --storage.tsdb.retention.time=100y
      - --web.listen-address=:9090
    volumes:
      - "{{.Work}}/config/prometheus.yml:/etc/prometheus/prometheus.yml:ro"
      - "{{.Work}}/data/prometheus:/prometheus"
{{- if .Loki}}
  loki:
    image: grafana/loki:{{.Versions.loki}}
    user: "{{.User}}"
    command: ["-config.file=/etc/loki/config.yml"]
    volumes:
      - "{{.Work}}/config/loki.yml:/etc/loki/config.yml:ro"
      - "{{.Work}}/data/loki:{{.LokiDir}}"
{{- end}}
{{- if .Pyroscope}}
  pyroscope:
    image: grafana/pyroscope:{{.Versions.pyroscope}}
    user: "{{.User}}"
    working_dir: {{.PyroscopeDir}}
    command: ["-config.file=/etc/pyroscope/config.yml"]
    volumes:
      - "{{.Work}}/config/pyroscope.yml:/etc/pyroscope/config.yml:ro"
      - "{{.Work}}/data/pyroscope:{{.PyroscopeDir}}"
{{- end}}
  postgres:
    image: {{.PostgresImage}}
    user: "{{.User}}"
    environment:
      POSTGRES_PASSWORD: {{.PGPass}}
      POSTGRES_DB: {{.PGDB}}
      PGDATA: /var/lib/postgresql/data/pgdata
    volumes:
      - "{{.Work}}/data/postgres:/var/lib/postgresql/data"
      - "{{.Work}}/postgres/init:/docker-entrypoint-initdb.d:ro"
      - "{{.Work}}/postgres/csv:/csv:ro"
  grafana:
    image: grafana/grafana:{{.Versions.grafana}}
    user: "{{.User}}"
    ports:
      - "127.0.0.1:{{.Port}}:3000"
    environment:
      GF_AUTH_ANONYMOUS_ENABLED: "true"
      GF_AUTH_ANONYMOUS_ORG_ROLE: Admin
      GF_AUTH_DISABLE_LOGIN_FORM: "true"
      GF_ANALYTICS_REPORTING_ENABLED: "false"
      GF_ANALYTICS_CHECK_FOR_UPDATES: "false"
      GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES: "false"
      GF_NEWS_NEWS_FEED_ENABLED: "false"
      GF_DASHBOARDS_MIN_REFRESH_INTERVAL: 1m
    volumes:
      - "{{.Work}}/data/grafana:/var/lib/grafana"
      - "{{.Work}}/grafana/provisioning:/etc/grafana/provisioning:ro"
      - "{{.Work}}/grafana/dashboards:/var/lib/grafana-dashboards:ro"
    depends_on:
      - prometheus
      - postgres
{{- if .Loki}}
      - loki
{{- end}}
{{- if .Pyroscope}}
      - pyroscope
{{- end}}
`

// composeEscape escapes s to be used inside a double-quoted string of the
// compose file: backslashes (Windows paths), quotes and "$" (interpolation).
func composeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", "$$").Replace(s)
}

func (v *viewer) writeCompose(services map[string]bool, port int) error {
	tmpl := template.Must(template.New("compose").Parse(composeTemplate))
	var buf bytes.Buffer
	err := tmpl.Execute(&buf, map[string]any{
		"Project":       v.project,
		"Versions":      v.versions,
		"User":          fmt.Sprintf("%d:%d", v.uid, v.gid),
		"Work":          composeEscape(v.work),
		"Loki":          services[CompLoki],
		"LokiDir":       v.dataDir(CompLoki, "/var/lib/loki"),
		"Pyroscope":     services[CompPyroscope],
		"PyroscopeDir":  v.dataDir(CompPyroscope, "/var/lib/pyroscope"),
		"PostgresImage": viewerPostgresImage,
		"PGPass":        viewerPGPass,
		"PGDB":          viewerPGDB,
		"Port":          port,
		"Subnet":        viewerSubnet(port),
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(v.work, "docker-compose.yml"), buf.Bytes(), 0o644)
}

// cachedExportRoot returns the local directory where an s3:// export is, or
// will be, downloaded.
func cachedExportRoot(opts ViewOptions) (string, error) {
	loc, err := ParseS3URL(opts.Source)
	if err != nil {
		return "", err
	}
	cache := opts.CacheDir
	if cache == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		cache = filepath.Join(base, "ltctl", "results")
	}
	return filepath.Join(cache, loc.Bucket, filepath.FromSlash(loc.Prefix)), nil
}

// downloadExport downloads an S3 export (and the per-run summaries next to it)
// into the cache, skipping objects already there, and returns the local root.
func downloadExport(ctx context.Context, opts ViewOptions) (string, error) {
	loc, err := ParseS3URL(opts.Source)
	if err != nil {
		return "", err
	}
	var awsCfg aws.Config
	if opts.AWS != nil {
		awsCfg = *opts.AWS
	} else if awsCfg, err = config.LoadDefaultConfig(ctx); err != nil {
		return "", fmt.Errorf("failed to load AWS config: %w", err)
	}
	client := s3.NewFromConfig(awsCfg)

	root, err := cachedExportRoot(opts)
	if err != nil {
		return "", err
	}

	data, err := readObject(ctx, client, loc.Bucket, loc.Key(ManifestName))
	if err != nil {
		return "", fmt.Errorf("failed to read %s: %w", loc.Key(ManifestName), err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return "", fmt.Errorf("invalid manifest: %w", err)
	}

	fetch := func(key, dst string, size int64) error {
		if st, err := os.Stat(dst); err == nil && (size == 0 || st.Size() == size) {
			return nil
		}
		mlog.Info("Downloading", mlog.String("key", key))
		return downloadObject(ctx, client, loc.Bucket, key, dst)
	}
	for name, obj := range m.Objects {
		if err := validateObjectName(name); err != nil {
			return "", err
		}
		if err := fetch(loc.Key(name), filepath.Join(root, filepath.FromSlash(name)), obj.Size); err != nil {
			return "", fmt.Errorf("failed to download %s: %w", name, err)
		}
	}
	// Per-run summaries live next to the export: <cluster>/runs/<dir>/...
	clusterLoc := S3Location{Bucket: loc.Bucket, Prefix: path.Dir(loc.Prefix)}
	clusterDir := filepath.Dir(root)
	for _, obj := range m.RunSummaries {
		if err := validateObjectName(obj.Name); err != nil {
			return "", err
		}
		if err := fetch(clusterLoc.Key(obj.Name), filepath.Join(clusterDir, filepath.FromSlash(obj.Name)), obj.Size); err != nil {
			mlog.Warn("failed to download a run summary", mlog.String("name", obj.Name), mlog.Err(err))
		}
	}
	for _, run := range m.Runs {
		key := clusterLoc.Key(path.Join(RunsDir, RunDirName(run), RunManifestName))
		_ = fetch(key, filepath.Join(clusterDir, RunsDir, RunDirName(run), RunManifestName), 0)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestName), data, 0o644); err != nil {
		return "", err
	}
	return root, nil
}
