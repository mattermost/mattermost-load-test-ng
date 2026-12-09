// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
	"gopkg.in/yaml.v3"
)

const (
	guardScriptPath     = "/usr/local/bin/lt-export-guard"
	guardPostScriptPath = "/usr/local/bin/lt-export-guard-post"
	guardRuntimeMax     = "6h"
	heartbeatInterval   = 60 * time.Second
	// stopWaitTimeout bounds the wait for the services to stop. Loki's unit
	// has TimeoutSec=120.
	stopWaitTimeout = 4 * time.Minute
)

// guardScript holds the export lock, stops the services, and exits when ltctl
// stops refreshing the heartbeat file. It runs as the main process of a
// transient systemd unit; ExecStopPost (guardPostScript) restarts the services
// whichever way the unit ends.
const guardScript = `#!/bin/bash
# Managed by ltctl results export. Do not edit.
set -u
ID="$1"
shift
# The services to stop, and to restart afterwards: those that were running.
SERVICES="$*"
OWNER="/run/lt-export.owner-${ID}"
HB="/run/lt-export.hb-${ID}"

exec 9>/run/lt-export.lock
if ! flock -n 9; then
  echo "another export holds /run/lt-export.lock" >&2
  exit 1
fi

# Only the owner of the lock restarts the services in the post script.
echo "${SERVICES}" > "${OWNER}"
touch "${HB}"

curl -s -m 60 -X POST http://localhost:3100/flush >/dev/null 2>&1 || true
if [ -n "${SERVICES}" ]; then
  systemctl stop ${SERVICES}
fi

while true; do
  now=$(date +%s)
  hb=$(stat -c %Y "${HB}" 2>/dev/null || echo 0)
  if [ $((now - hb)) -ge 300 ]; then
    echo "heartbeat is stale, ending export guard" >&2
    exit 0
  fi
  sleep 15
done
`

const guardPostScript = `#!/bin/bash
# Managed by ltctl results export. Do not edit.
ID="$1"
if [ -e "/run/lt-export.owner-${ID}" ]; then
  for svc in $(cat "/run/lt-export.owner-${ID}"); do
    systemctl start "${svc}" || echo "failed to start ${svc}" >&2
  done
fi
rm -f "/run/lt-export.owner-${ID}" "/run/lt-export.hb-${ID}"
`

// nodeArchive is a data directory archived from the metrics instance.
type nodeArchive struct {
	component string
	dir       string
	// err is set when the directory could not be determined or is unusable.
	err error
}

// metricsNodeInfo is what is learned about the metrics instance before archiving.
type metricsNodeInfo struct {
	versions map[string]string
	archives []nodeArchive
	dataDirs map[string]string
}

var (
	promVersionRe  = regexp.MustCompile(`prometheus, version ([0-9][^ ]*)`)
	lokiVersionRe  = regexp.MustCompile(`loki, version ([0-9][^ ]*)`)
	pyroVersionRe  = regexp.MustCompile(`(?i)pyroscope, version ([0-9][^ ]*)`)
	grafVersionRe  = regexp.MustCompile(`[Vv]ersion ([0-9][^ ]*)`)
	tsdbPathFlagRe = regexp.MustCompile(`--storage\.tsdb\.path[= ]+(\S+)`)
)

func firstMatch(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// inspectMetricsNode detects tool versions and data directories.
func inspectMetricsNode(sshc *ssh.Client) metricsNodeInfo {
	info := metricsNodeInfo{versions: map[string]string{}, dataDirs: map[string]string{}}

	run := func(cmd string) string {
		out, _ := sshc.RunCommand(cmd)
		return string(out)
	}

	info.versions["prometheus"] = firstMatch(promVersionRe, run("prometheus --version 2>&1 | head -1"))
	info.versions["loki"] = firstMatch(lokiVersionRe, run("loki --version 2>&1 | head -1"))
	info.versions["pyroscope"] = firstMatch(pyroVersionRe, run("pyroscope --version 2>&1 | head -1"))
	info.versions["grafana"] = firstMatch(grafVersionRe, run("grafana server -v 2>/dev/null || grafana-server -v 2>/dev/null"))

	// Prometheus.
	prom := nodeArchive{component: CompPrometheus}
	args := run("ps -o args= -C prometheus 2>/dev/null; cat /etc/default/prometheus 2>/dev/null; systemctl cat prometheus 2>/dev/null")
	switch {
	case strings.Contains(args, "--storage.local.path"):
		prom.err = fmt.Errorf("the metrics instance runs Prometheus %s with the v1 local storage, which modern Prometheus cannot read; upgrade the deployment's Prometheus to 2.x to export it", info.versions["prometheus"])
	default:
		prom.dir = firstMatch(tsdbPathFlagRe, args)
		if prom.dir == "" {
			prom.dir = "/var/lib/prometheus/metrics2"
		}
		prom.dir = strings.Trim(prom.dir, `"'`)
	}
	if v := info.versions["prometheus"]; prom.err == nil && v != "" && strings.HasPrefix(v, "1.") {
		prom.err = fmt.Errorf("prometheus %s (major < 2) is not supported", v)
	}
	info.archives = append(info.archives, prom)

	// Loki.
	loki := nodeArchive{component: CompLoki}
	lokiCfg := run("cat /etc/loki/config.yml 2>/dev/null")
	loki.dir = lokiPathPrefix(lokiCfg)
	info.archives = append(info.archives, loki)

	// Pyroscope.
	pyro := nodeArchive{component: CompPyroscope}
	pyro.dir = pyroscopeDataRoot(run("cat /etc/pyroscope/config.yml 2>/dev/null"))
	info.archives = append(info.archives, pyro)

	for _, a := range info.archives {
		if a.err == nil && a.dir != "" {
			info.dataDirs[a.component] = a.dir
		}
	}
	return info
}

// lokiPathPrefix returns common.path_prefix from a Loki config, defaulting to
// the package default /tmp/loki.
func lokiPathPrefix(cfg string) string {
	var parsed struct {
		Common struct {
			PathPrefix string `yaml:"path_prefix"`
		} `yaml:"common"`
	}
	if err := yaml.Unmarshal([]byte(cfg), &parsed); err == nil && parsed.Common.PathPrefix != "" {
		return parsed.Common.PathPrefix
	}
	return "/tmp/loki"
}

// pyroscopeDataRoot returns the directory to archive for Pyroscope: the
// packaged working directory, unless the configured data path lives elsewhere.
func pyroscopeDataRoot(cfg string) string {
	var parsed struct {
		PyroscopeDB struct {
			DataPath string `yaml:"data_path"`
		} `yaml:"pyroscopedb"`
	}
	root := terraform.PyroscopeDataDir
	if err := yaml.Unmarshal([]byte(cfg), &parsed); err == nil {
		p := parsed.PyroscopeDB.DataPath
		if path.IsAbs(p) && !strings.HasPrefix(path.Clean(p)+"/", root+"/") {
			return path.Dir(path.Clean(p))
		}
	}
	return root
}

// exportNodeConfigs stores the live configuration files of the metrics instance;
// the viewer derives its own configs from them.
func exportNodeConfigs(ctx context.Context, sshc *ssh.Client, out Output) error {
	files := map[string]string{
		"configs/prometheus.yml":              "/etc/prometheus/prometheus.yml",
		"configs/loki.yml":                    "/etc/loki/config.yml",
		"configs/pyroscope.yml":               "/etc/pyroscope/config.yml",
		"configs/alloy.alloy":                 "/etc/alloy/config.alloy",
		"configs/grafana.ini":                 "/etc/grafana/grafana.ini",
		"configs/grafana-datasources.yaml":    "/etc/grafana/provisioning/datasources/datasource.yaml",
		"configs/grafana-dashboard-prov.yaml": "/etc/grafana/provisioning/dashboards/dashboard.yaml",
	}
	var errs []error
	for name, src := range files {
		data, err := sshc.RunCommand(fmt.Sprintf("sudo cat %q", src))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src, err))
			continue
		}
		if err := putBytes(ctx, out, name, data); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// guard manages the transient systemd unit that keeps the metrics services
// stopped while their data is archived.
type guard struct {
	sshc *ssh.Client
	id   string
	unit string
	// wasActive are the services that were running before the export.
	wasActive []string

	stopHB chan struct{}
	hbDone sync.WaitGroup
}

func newGuard(sshc *ssh.Client, id string) *guard {
	return &guard{sshc: sshc, id: id, unit: "lt-export-" + id}
}

func (g *guard) run(cmd string) (string, error) {
	out, err := g.sshc.RunCommand(cmd)
	return strings.TrimSpace(string(out)), err
}

// start installs the scripts, refuses to run if another export is active,
// starts the guard unit and waits until the services are stopped.
func (g *guard) start(ctx context.Context) error {
	active, _ := g.run("systemctl list-units 'lt-export-*' --state=active --no-legend --plain 2>/dev/null | awk '{print $1}'")
	if active != "" {
		return fmt.Errorf("another export is in progress on the metrics instance (active units: %s); wait for it to finish or stop it with `sudo systemctl stop <unit>`", strings.ReplaceAll(active, "\n", ", "))
	}
	if leftovers, _ := g.run("systemctl list-units 'lt-export-*' --all --no-legend --plain 2>/dev/null | awk '{print $1}'"); leftovers != "" {
		mlog.Warn("found leftover export guard units from earlier exports; resetting them", mlog.String("units", leftovers))
		_, _ = g.run("sudo systemctl reset-failed 'lt-export-*' 2>/dev/null")
	}

	g.wasActive = nil
	for _, svc := range metricsServices {
		if state, _ := g.run("systemctl is-active " + svc); state == "active" {
			g.wasActive = append(g.wasActive, svc)
		}
	}

	for p, content := range map[string]string{guardScriptPath: guardScript, guardPostScriptPath: guardPostScript} {
		if out, err := g.sshc.Upload(strings.NewReader(content), p, true); err != nil {
			return fmt.Errorf("failed to upload %s: %s: %w", p, out, err)
		}
		if out, err := g.run(fmt.Sprintf("sudo chmod 0755 %s && sudo chown root:root %s", p, p)); err != nil {
			return fmt.Errorf("failed to install %s: %s: %w", p, out, err)
		}
	}

	cmd := fmt.Sprintf("sudo systemd-run --unit=%s --property=RuntimeMaxSec=%s --property=ExecStopPost='%s %s' %s %s %s",
		g.unit, guardRuntimeMax, guardPostScriptPath, g.id, guardScriptPath, g.id, strings.Join(g.wasActive, " "))
	if out, err := g.run(cmd); err != nil {
		return fmt.Errorf("failed to start the export guard unit: %s: %w", out, err)
	}

	// Heartbeat from now on: the guard touches the file itself at start, and
	// stopping the services can take up to ~2 minutes.
	g.stopHB = make(chan struct{})
	g.hbDone.Add(1)
	go g.heartbeat()

	deadline := time.Now().Add(stopWaitTimeout)
	for {
		state, _ := g.run("systemctl is-active " + g.unit)
		if state != "active" && state != "activating" {
			g.stopHeartbeat()
			logs, _ := g.run("journalctl -u " + g.unit + " --no-pager -n 20 2>/dev/null")
			return fmt.Errorf("the export guard unit is %q instead of running: %s", state, logs)
		}
		states, _ := g.run("systemctl is-active prometheus loki pyroscope")
		if allInactive(states) {
			mlog.Info("metrics services stopped for export", mlog.String("states", strings.ReplaceAll(states, "\n", ",")))
			return nil
		}
		if time.Now().After(deadline) {
			g.stop()
			return fmt.Errorf("timed out waiting for the metrics services to stop (states: %s)", strings.ReplaceAll(states, "\n", ","))
		}
		select {
		case <-ctx.Done():
			g.stop()
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// allInactive reports whether no line of systemctl is-active output says the
// unit is still active or stopping.
func allInactive(states string) bool {
	for _, line := range strings.Split(states, "\n") {
		line = strings.TrimSpace(line)
		if line == "active" || line == "deactivating" || line == "activating" || line == "reloading" {
			return false
		}
	}
	return true
}

func (g *guard) heartbeat() {
	defer g.hbDone.Done()
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-g.stopHB:
			return
		case <-ticker.C:
			if _, err := g.run(fmt.Sprintf("sudo touch /run/lt-export.hb-%s", g.id)); err != nil {
				mlog.Warn("failed to refresh the export heartbeat", mlog.Err(err))
			}
		}
	}
}

func (g *guard) stopHeartbeat() {
	if g.stopHB != nil {
		close(g.stopHB)
		g.hbDone.Wait()
		g.stopHB = nil
	}
}

// stop ends the guard unit, which restarts the services, and waits for them.
func (g *guard) stop() {
	g.stopHeartbeat()
	if out, err := g.run("sudo systemctl stop " + g.unit); err != nil {
		mlog.Error("failed to stop the export guard unit; services restart once the heartbeat goes stale (~5 min)", mlog.String("output", out), mlog.Err(err))
		return
	}
	if len(g.wasActive) == 0 {
		return
	}
	check := "systemctl is-active " + strings.Join(g.wasActive, " ")
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		states, _ := g.run(check)
		if allActive(states) {
			mlog.Info("metrics services restarted", mlog.String("services", strings.Join(g.wasActive, ",")))
			return
		}
		time.Sleep(3 * time.Second)
	}
	states, _ := g.run(check)
	mlog.Warn("metrics services did not all come back after the export", mlog.String("states", strings.ReplaceAll(states, "\n", ",")))
}

var metricsServices = []string{"prometheus", "loki", "pyroscope"}

func allActive(states string) bool {
	for _, line := range strings.Split(strings.TrimSpace(states), "\n") {
		if strings.TrimSpace(line) != "active" {
			return false
		}
	}
	return true
}

// archiveDir streams `tar | zstd` of dir on the metrics instance into out.
// pipefail makes any tar error (including "file changed as we read it") fail
// the component.
func archiveDir(ctx context.Context, sshc *ssh.Client, dir, name string, out Output) (ObjectInfo, error) {
	if strings.ContainsAny(dir, `'"$`+"`") {
		return ObjectInfo{}, fmt.Errorf("refusing to archive suspicious path %q", dir)
	}
	inner := fmt.Sprintf("sudo test -d '%[1]s' || { echo 'directory %[1]s does not exist' >&2; exit 2; }; sudo tar -C '%[1]s' -cf - . | zstd -T0 -3 -q -c", dir)
	cmd := "bash -o pipefail -c " + shellQuote(inner)

	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(sshc.RunStreamingContext(ctx, cmd, pw))
	}()
	info, err := out.Put(ctx, name, pr)
	// Unblock the writer if Put returned early.
	pr.CloseWithError(errors.New("reader closed"))
	return info, err
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ensureZstd installs zstd on the metrics instance if missing (deployments
// created before it was added to the provisioners).
func ensureZstd(sshc *ssh.Client) error {
	cmd := "command -v zstd >/dev/null 2>&1 || (sudo apt-get install -y zstd >/dev/null 2>&1 || sudo dnf install -y zstd >/dev/null 2>&1); command -v zstd"
	if out, err := sshc.RunCommand(cmd); err != nil {
		return fmt.Errorf("zstd is not available on the metrics instance and could not be installed: %s: %w", out, err)
	}
	return nil
}

// exportMetricsNode archives Prometheus, Loki and Pyroscope. The services are
// stopped (by the guard unit) only while the data is being streamed.
func exportMetricsNode(ctx context.Context, env *Env, id string, out Output, want map[string]bool, results map[string]*ComponentResult, mut *sync.Mutex) (metricsNodeInfo, error) {
	set := func(comp string, res *ComponentResult) {
		mut.Lock()
		defer mut.Unlock()
		results[comp] = res
	}

	sshc, err := env.metricsClient()
	if err != nil {
		return metricsNodeInfo{}, err
	}
	defer sshc.Close()

	info := inspectMetricsNode(sshc)
	if err := exportNodeConfigs(ctx, sshc, out); err != nil {
		env.Warn("some metrics instance config files could not be exported: %s", err)
	}

	var todo []nodeArchive
	for _, a := range info.archives {
		if !want[a.component] {
			continue
		}
		if a.err != nil {
			set(a.component, &ComponentResult{Status: StatusFailed, Error: a.err.Error(), Critical: true, Finished: time.Now().UTC()})
			continue
		}
		todo = append(todo, a)
	}
	if len(todo) == 0 {
		return info, nil
	}

	if err := ensureZstd(sshc); err != nil {
		for _, a := range todo {
			set(a.component, &ComponentResult{Status: StatusFailed, Error: err.Error(), Critical: true, Finished: time.Now().UTC()})
		}
		return info, nil
	}

	for _, a := range todo {
		if size, err := sshc.RunCommand(fmt.Sprintf("sudo du -sh '%s' 2>/dev/null | cut -f1", a.dir)); err == nil {
			mlog.Info("archiving metrics instance data", mlog.String("component", a.component), mlog.String("dir", a.dir), mlog.String("size", strings.TrimSpace(string(size))))
		}
	}

	g := newGuard(sshc, id)
	if err := g.start(ctx); err != nil {
		for _, a := range todo {
			set(a.component, &ComponentResult{Status: StatusFailed, Error: err.Error(), Critical: true, Finished: time.Now().UTC()})
		}
		return info, nil
	}
	defer g.stop()

	for _, a := range todo {
		start := time.Now()
		name := a.component + ".tar.zst"
		res := &ComponentResult{Critical: true}
		obj, err := archiveDir(ctx, sshc, a.dir, name, out)
		if err != nil {
			res.Status = StatusFailed
			res.Error = err.Error()
			mlog.Error("failed to archive metrics instance data", mlog.String("component", a.component), mlog.Err(err))
		} else {
			res.Status = StatusOK
			res.Objects = []string{obj.Name}
			mlog.Info("archived metrics instance data", mlog.String("component", a.component), mlog.Int("bytes", int(obj.Size)))
		}
		res.Duration = time.Since(start).Round(time.Second).String()
		res.Finished = time.Now().UTC()
		set(a.component, res)
	}

	return info, nil
}
