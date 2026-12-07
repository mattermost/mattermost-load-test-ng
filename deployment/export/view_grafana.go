// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/shared/mlog"
	"gopkg.in/yaml.v3"
)

// grafanaDatasource is a datasource as returned by the Grafana API.
type grafanaDatasource struct {
	UID       string         `json:"uid"`
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	IsDefault bool           `json:"isDefault"`
	JSONData  map[string]any `json:"jsonData"`
}

// provisionedDatasource is a datasource in a provisioning file.
type provisionedDatasource struct {
	Name           string            `yaml:"name"`
	Type           string            `yaml:"type"`
	UID            string            `yaml:"uid"`
	Access         string            `yaml:"access"`
	URL            string            `yaml:"url"`
	User           string            `yaml:"user,omitempty"`
	IsDefault      bool              `yaml:"isDefault"`
	Editable       bool              `yaml:"editable"`
	JSONData       map[string]any    `yaml:"jsonData,omitempty"`
	SecureJSONData map[string]string `yaml:"secureJsonData,omitempty"`
}

// viewerDatasourceURLs maps the datasource types the viewer serves to their
// compose service URL.
var viewerDatasourceURLs = map[string]string{
	"prometheus":                   "http://prometheus:9090",
	"loki":                         "http://loki:3100",
	"grafana-pyroscope-datasource": "http://pyroscope:4040",
	"phlare":                       "http://pyroscope:4040",
}

// postgresDatasourceType returns the Postgres datasource plugin id of a
// Grafana version.
func postgresDatasourceType(grafanaVersion string) string {
	if compareVersions(grafanaVersion, "11.0.0") >= 0 {
		return "grafana-postgresql-datasource"
	}
	return "postgres"
}

// viewerDatasources returns the provisioned datasources: the exported ones the
// viewer can serve, keeping their UIDs and names so dashboards resolve them,
// plus any missing Prometheus/Loki/Pyroscope datasource and the Postgres one.
func viewerDatasources(exported []grafanaDatasource, services map[string]bool, grafanaVersion string) ([]provisionedDatasource, map[string]string) {
	var out []provisionedDatasource
	uids := map[string]string{}
	usedUID := map[string]bool{}
	usedName := map[string]bool{}
	hasDefault := false
	serves := func(typ string) bool {
		switch typ {
		case "prometheus":
			return true
		case "loki":
			return services[CompLoki]
		case "grafana-pyroscope-datasource", "phlare":
			return services[CompPyroscope]
		}
		return false
	}
	for _, ds := range exported {
		url, ok := viewerDatasourceURLs[ds.Type]
		if !ok || !serves(ds.Type) || ds.UID == "" || usedUID[ds.UID] {
			continue
		}
		jsonData := ds.JSONData
		isDefault := ds.IsDefault && !hasDefault
		hasDefault = hasDefault || isDefault
		out = append(out, provisionedDatasource{
			Name: ds.Name, Type: ds.Type, UID: ds.UID, Access: "proxy", URL: url,
			IsDefault: isDefault, Editable: true, JSONData: jsonData,
		})
		usedUID[ds.UID], usedName[ds.Name] = true, true
		kind := ds.Type
		if kind == "phlare" {
			kind = "grafana-pyroscope-datasource"
		}
		if _, ok := uids[kind]; !ok || ds.IsDefault {
			uids[kind] = ds.UID
		}
	}
	add := func(kind, uid, name, url string) {
		if _, ok := uids[kind]; ok {
			return
		}
		for usedName[name] {
			name += " (export)"
		}
		out = append(out, provisionedDatasource{Name: name, Type: kind, UID: uid, Access: "proxy", URL: url, Editable: true})
		uids[kind] = uid
		usedName[name] = true
	}
	add("prometheus", viewerPromUID, "Prometheus", viewerDatasourceURLs["prometheus"])
	if services[CompLoki] {
		add("loki", viewerLokiUID, "Loki", viewerDatasourceURLs["loki"])
	}
	if services[CompPyroscope] {
		add("grafana-pyroscope-datasource", viewerPyroUID, "Pyroscope", viewerDatasourceURLs["grafana-pyroscope-datasource"])
	}
	if !hasDefault {
		for i := range out {
			if out[i].UID == uids["prometheus"] {
				out[i].IsDefault = true
			}
		}
	}

	pgType := postgresDatasourceType(grafanaVersion)
	out = append(out, provisionedDatasource{
		Name: "Mattermost summary (export)", Type: pgType, UID: viewerPGUID, Access: "proxy",
		URL: "postgres:5432", User: "postgres", Editable: true,
		JSONData: map[string]any{
			"database": viewerPGDB, "sslmode": "disable", "postgresVersion": 1600, "timescaledb": false,
		},
		SecureJSONData: map[string]string{"password": viewerPGPass},
	})
	uids["postgres"] = viewerPGUID
	uids["postgres_type"] = pgType
	return out, uids
}

// dashboardWindow is the time range dashboards open on: the last run, or the
// deployment's lifetime.
func dashboardWindow(m *Manifest) (time.Time, time.Time) {
	if n := len(m.Runs); n > 0 {
		run := m.Runs[n-1]
		end := run.Stop
		if end.IsZero() || end.Before(run.Start) {
			end = m.Lifetime.End
		}
		if end.IsZero() || end.Before(run.Start) {
			end = run.Start.Add(time.Hour)
		}
		return run.Start.Add(-5 * time.Minute), end.Add(5 * time.Minute)
	}
	if !m.Lifetime.Start.IsZero() {
		return m.Lifetime.Start, m.Lifetime.End
	}
	return m.CreatedAt.Add(-24 * time.Hour), m.CreatedAt
}

// rewriteDashboard turns an exported dashboard (a Grafana API response) into a
// provisioned dashboard opening on [from, to], with auto-refresh removed. It
// returns the dashboard and its folder title.
func rewriteDashboard(raw []byte, from, to time.Time) (map[string]any, string, error) {
	var resp struct {
		Dashboard map[string]any `json:"dashboard"`
		Meta      struct {
			FolderTitle string `json:"folderTitle"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, "", err
	}
	d := resp.Dashboard
	if d == nil {
		return nil, "", fmt.Errorf("no dashboard in the API response")
	}
	delete(d, "id")
	delete(d, "version")
	d["refresh"] = ""
	d["time"] = map[string]any{
		"from": from.UTC().Format("2006-01-02T15:04:05.000Z"),
		"to":   to.UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	if tp, ok := d["timepicker"].(map[string]any); ok {
		delete(tp, "refresh_intervals")
	}
	folder := resp.Meta.FolderTitle
	if folder == "General" {
		folder = ""
	}
	return d, folder, nil
}

func (v *viewer) writeGrafana(services map[string]bool) error {
	dsDir, err := v.mkdir("grafana", "provisioning", "datasources")
	if err != nil {
		return err
	}
	dbProvDir, err := v.mkdir("grafana", "provisioning", "dashboards")
	if err != nil {
		return err
	}
	for _, sub := range []string{"plugins", "alerting", "notifiers"} {
		if _, err := v.mkdir("grafana", "provisioning", sub); err != nil {
			return err
		}
	}
	dashDir := filepath.Join(v.work, "grafana", "dashboards")
	// Rewritten on every run.
	if err := os.RemoveAll(dashDir); err != nil {
		return err
	}
	if err := os.MkdirAll(dashDir, 0o755); err != nil {
		return err
	}

	var exported []grafanaDatasource
	if data, err := os.ReadFile(filepath.Join(v.root, "grafana", "datasources.json")); err == nil {
		if err := json.Unmarshal(data, &exported); err != nil {
			mlog.Warn("invalid grafana/datasources.json", mlog.Err(err))
		}
	}
	datasources, uids := viewerDatasources(exported, services, v.versions["grafana"])
	dsYAML, err := yaml.Marshal(map[string]any{"apiVersion": 1, "datasources": datasources})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dsDir, "datasources.yaml"), dsYAML, 0o644); err != nil {
		return err
	}

	prov := `apiVersion: 1
providers:
  - name: ltctl-export
    orgId: 1
    type: file
    disableDeletion: false
    allowUiUpdates: true
    options:
      path: /var/lib/grafana-dashboards
      foldersFromFilesStructure: true
`
	if err := os.WriteFile(filepath.Join(dbProvDir, "dashboards.yaml"), []byte(prov), 0o644); err != nil {
		return err
	}

	from, to := dashboardWindow(v.manifest)
	files, _ := filepath.Glob(filepath.Join(v.root, "grafana", "dashboards", "*.json"))
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		d, folder, err := rewriteDashboard(raw, from, to)
		if err != nil {
			mlog.Warn("skipping an invalid exported dashboard", mlog.String("file", file), mlog.Err(err))
			continue
		}
		dir := dashDir
		if folder != "" {
			dir = filepath.Join(dashDir, folderDirName(folder))
		}
		if err := writeDashboard(filepath.Join(dir, filepath.Base(file)), d); err != nil {
			return err
		}
	}

	bundled := map[string]map[string]any{
		"aws-exported.json":       awsDashboard(uids["prometheus"], v.manifest, from, to),
		"mattermost-summary.json": mattermostDashboard(uids["postgres"], uids["postgres_type"], from, to),
	}
	for name, d := range bundled {
		if err := writeDashboard(filepath.Join(dashDir, folderDirName(viewerFolderLT), name), d); err != nil {
			return err
		}
	}
	return nil
}

// folderDirName returns the directory for a Grafana folder: Grafana names
// folders after the directories, so only path separators are replaced.
func folderDirName(folder string) string {
	name := strings.Trim(strings.NewReplacer("/", "-", "\\", "-").Replace(folder), ". ")
	if name == "" {
		return "_"
	}
	return name
}

func writeDashboard(file string, d map[string]any) error {
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o644)
}

// dashboardBuilder lays out panels on a 24-column grid.
type dashboardBuilder struct {
	panels []any
	x, y   int
	rowH   int
	nextID int
}

func (b *dashboardBuilder) row(title string) {
	if b.x > 0 {
		b.y += b.rowH
		b.x, b.rowH = 0, 0
	}
	b.nextID++
	b.panels = append(b.panels, map[string]any{
		"id": b.nextID, "type": "row", "title": title, "collapsed": false,
		"gridPos": map[string]int{"x": 0, "y": b.y, "w": 24, "h": 1},
	})
	b.y++
}

func (b *dashboardBuilder) add(panel map[string]any, w, h int) {
	if b.x+w > 24 {
		b.y += b.rowH
		b.x, b.rowH = 0, 0
	}
	b.nextID++
	panel["id"] = b.nextID
	panel["gridPos"] = map[string]int{"x": b.x, "y": b.y, "w": w, "h": h}
	b.panels = append(b.panels, panel)
	b.x += w
	if h > b.rowH {
		b.rowH = h
	}
}

func newDashboard(uid, title string, tags []string, from, to time.Time, panels []any, templating []any) map[string]any {
	return map[string]any{
		"uid":           uid,
		"title":         title,
		"tags":          tags,
		"editable":      true,
		"schemaVersion": 39,
		"refresh":       "",
		"time": map[string]any{
			"from": from.UTC().Format("2006-01-02T15:04:05.000Z"),
			"to":   to.UTC().Format("2006-01-02T15:04:05.000Z"),
		},
		"panels":      panels,
		"templating":  map[string]any{"list": templating},
		"annotations": map[string]any{"list": []any{}},
	}
}

func promTS(ds, title, unit string, targets ...[2]string) map[string]any {
	var ts []any
	for i, t := range targets {
		ts = append(ts, map[string]any{
			"refId":        string(rune('A' + i)),
			"datasource":   map[string]any{"type": "prometheus", "uid": ds},
			"expr":         t[0],
			"legendFormat": t[1],
		})
	}
	return map[string]any{
		"type":       "timeseries",
		"title":      title,
		"datasource": map[string]any{"type": "prometheus", "uid": ds},
		"targets":    ts,
		"fieldConfig": map[string]any{
			"defaults":  map[string]any{"unit": unit, "custom": map[string]any{"showPoints": "never", "lineWidth": 1}},
			"overrides": []any{},
		},
		"options": map[string]any{
			"legend":  map[string]any{"displayMode": "table", "placement": "bottom", "calcs": []string{"mean", "max"}},
			"tooltip": map[string]any{"mode": "multi", "sort": "desc"},
		},
	}
}

// exportedComponent reports whether the export holds data of a component.
func exportedComponent(m *Manifest, comp string) bool {
	res := m.Components[comp]
	return res != nil && (res.Status == StatusOK || res.Status == StatusPartial)
}

func awsDashboard(ds string, m *Manifest, from, to time.Time) map[string]any {
	b := &dashboardBuilder{}
	db := `{role="db"}`

	b.row("RDS (CloudWatch)")
	b.add(promTS(ds, "CPU utilization", "percent", [2]string{"cloudwatch_rds_cpu_utilization_average" + db, "{{name}}"}), 12, 8)
	b.add(promTS(ds, "Database connections", "short", [2]string{"cloudwatch_rds_database_connections_average" + db, "{{name}}"}), 12, 8)
	b.add(promTS(ds, "Freeable memory", "bytes", [2]string{"cloudwatch_rds_freeable_memory_average" + db, "{{name}}"}), 8, 8)
	b.add(promTS(ds, "IOPS", "iops",
		[2]string{"cloudwatch_rds_read_iops_average" + db, "read {{name}}"},
		[2]string{"cloudwatch_rds_write_iops_average" + db, "write {{name}}"}), 8, 8)
	b.add(promTS(ds, "Latency", "s",
		[2]string{"cloudwatch_rds_read_latency_average" + db, "read {{name}}"},
		[2]string{"cloudwatch_rds_write_latency_average" + db, "write {{name}}"},
		[2]string{"cloudwatch_rds_commit_latency_average" + db + " / 1000", "commit {{name}}"}), 8, 8)
	b.add(promTS(ds, "Replica lag", "ms", [2]string{"cloudwatch_rds_aurora_replica_lag_average" + db, "{{name}}"}), 8, 8)
	b.add(promTS(ds, "Buffer cache hit ratio", "percent", [2]string{"cloudwatch_rds_buffer_cache_hit_ratio_average" + db, "{{name}}"}), 8, 8)
	b.add(promTS(ds, "Network throughput", "Bps",
		[2]string{"cloudwatch_rds_network_receive_throughput_average" + db, "rx {{name}}"},
		[2]string{"cloudwatch_rds_network_transmit_throughput_average" + db, "tx {{name}}"}), 8, 8)
	b.add(promTS(ds, "DB load (CloudWatch)", "short",
		[2]string{"cloudwatch_rds_db_load_average" + db, "total {{name}}"},
		[2]string{"cloudwatch_rds_db_load_cpu_average" + db, "cpu {{name}}"},
		[2]string{"cloudwatch_rds_db_load_non_cpu_average" + db, "non-cpu {{name}}"}), 12, 8)
	b.add(promTS(ds, "Deadlocks / transactions", "short",
		[2]string{"cloudwatch_rds_deadlocks_average" + db, "deadlocks {{name}}"},
		[2]string{"cloudwatch_rds_commit_throughput_average" + db, "commits {{name}}"}), 12, 8)

	b.row("Performance Insights")
	b.add(promTS(ds, "DB load by wait event", "short",
		[2]string{`sum by (instance, db_wait_event_name) (pi_db_load_avg{group="db.wait_event"})`, "{{instance}} {{db_wait_event_name}}"}), 12, 9)
	b.add(promTS(ds, "DB load by wait event type", "short",
		[2]string{`sum by (instance, db_wait_event_type) (pi_db_load_avg{group="db.wait_event_type"})`, "{{instance}} {{db_wait_event_type}}"}), 12, 9)
	b.add(promTS(ds, "Top SQL by DB load (see the pi_top_sql table for statements)", "short",
		[2]string{`topk(15, pi_db_load_avg{group="db.sql_tokenized"})`, "{{instance}} {{db_sql_tokenized_id}}"}), 12, 9)
	b.add(promTS(ds, "DB load by user / application", "short",
		[2]string{`sum by (instance, db_user_name) (pi_db_load_avg{group="db.user"})`, "{{instance}} {{db_user_name}}"},
		[2]string{`sum by (instance, db_application_name) (pi_db_load_avg{group="db.application"})`, "{{instance}} {{db_application_name}}"}), 12, 9)
	b.add(promTS(ds, "DB load, 1 s resolution (during runs)", "short",
		[2]string{`sum by (instance) (pi_db_load_avg_1s{group=""})`, "{{instance}}"}), 24, 8)

	// Left out when Enhanced Monitoring was disabled (or not exported).
	if exportedComponent(m, CompAWSEnhancedMonitor) {
		b.row("RDS Enhanced Monitoring (OS)")
		b.add(promTS(ds, "OS CPU", "percent",
			[2]string{"rds_os_cpu_utilization_total", "{{instance}}"}), 8, 8)
		b.add(promTS(ds, "Load average (1m)", "short",
			[2]string{"rds_os_load_average_minute_one", "{{instance}}"}), 8, 8)
		b.add(promTS(ds, "Free memory", "kbytes",
			[2]string{"rds_os_memory_free", "{{instance}}"}), 8, 8)
	}

	b.row("EC2 (CloudWatch)")
	b.add(promTS(ds, "CPU utilization", "percent",
		[2]string{`cloudwatch_ec2_cpu_utilization_average`, "{{role}} {{name}}"}), 12, 8)
	b.add(promTS(ds, "Network", "Bps",
		[2]string{`cloudwatch_ec2_network_in_sum / 60`, "in {{name}}"},
		[2]string{`cloudwatch_ec2_network_out_sum / 60`, "out {{name}}"}), 12, 8)
	b.add(promTS(ds, "CPU credit balance", "short",
		[2]string{`cloudwatch_ec2_cpu_credit_balance_average`, "{{name}}"}), 12, 8)
	b.add(promTS(ds, "EBS ops", "short",
		[2]string{`cloudwatch_ebs_volume_read_ops_sum`, "read {{name}}"},
		[2]string{`cloudwatch_ebs_volume_write_ops_sum`, "write {{name}}"}), 12, 8)

	b.row("ElastiCache / OpenSearch")
	b.add(promTS(ds, "ElastiCache CPU", "percent", [2]string{`cloudwatch_elasticache_cpu_utilization_average`, "{{name}}"}), 12, 8)
	b.add(promTS(ds, "OpenSearch CPU", "percent", [2]string{`cloudwatch_es_cpu_utilization_average`, "{{name}}"}), 12, 8)

	return newDashboard("lt-export-aws", "AWS (exported)", []string{"loadtest", "export"}, from, to, b.panels, nil)
}

func pgTablePanel(ds, dsType, title, sql string) map[string]any {
	return map[string]any{
		"type":       "table",
		"title":      title,
		"datasource": map[string]any{"type": dsType, "uid": ds},
		"targets": []any{map[string]any{
			"refId": "A", "datasource": map[string]any{"type": dsType, "uid": ds},
			"format": "table", "rawQuery": true, "editorMode": "code", "rawSql": sql,
		}},
		"options": map[string]any{"showHeader": true, "cellHeight": "sm"},
	}
}

func pgBarPanel(ds, dsType, title, sql string) map[string]any {
	p := pgTablePanel(ds, dsType, title, sql)
	p["type"] = "barchart"
	p["options"] = map[string]any{"orientation": "auto", "xTickLabelRotation": -45, "showValue": "never", "legend": map[string]any{"showLegend": true}}
	return p
}

func mattermostDashboard(ds, dsType string, from, to time.Time) map[string]any {
	b := &dashboardBuilder{}
	src := `source = '${source}'`

	b.row("Totals")
	b.add(pgTablePanel(ds, dsType, "Summaries", `SELECT source, label, mattermost_version, generated_at, instance, exact_counts FROM mm_sources ORDER BY generated_at`), 24, 6)
	b.add(pgTablePanel(ds, dsType, "Totals (rows: keys, columns: summaries)",
		`SELECT key, section, `+
			`string_agg(source || ': ' || value, '  |  ' ORDER BY source) AS values `+
			`FROM mm_summary GROUP BY key, section ORDER BY section DESC, key`), 24, 12)

	b.row("Teams and channels (${source})")
	b.add(pgTablePanel(ds, dsType, "Members per team", `SELECT name, displayname, members, admins, guests, left_members FROM mm_members_per_team WHERE `+src+` ORDER BY members DESC`), 12, 9)
	b.add(pgTablePanel(ds, dsType, "Channels by type", `SELECT type, archived, channels, posts, root_posts FROM mm_channels_by_type WHERE `+src+` ORDER BY type`), 12, 9)
	b.add(pgTablePanel(ds, dsType, "Top channels by posts", `SELECT team_name, name, displayname, type, posts, root_posts FROM mm_posts_per_channel WHERE `+src+` ORDER BY posts DESC LIMIT 100`), 12, 10)
	b.add(pgTablePanel(ds, dsType, "Top channels by members", `SELECT name, displayname, type, members, admins, guests FROM mm_members_per_channel WHERE `+src+` ORDER BY members DESC LIMIT 100`), 12, 10)
	b.add(pgBarPanel(ds, dsType, "Channels per user", `SELECT channels::text AS channels, users FROM mm_channels_per_user_histogram WHERE `+src+` ORDER BY channels::bigint`), 12, 8)
	b.add(pgBarPanel(ds, dsType, "Channel member count buckets", `SELECT min_members || '-' || max_members AS members, channels FROM mm_channel_member_count_histogram WHERE `+src+` ORDER BY bucket`), 12, 8)

	b.row("Posts (${source})")
	b.add(pgBarPanel(ds, dsType, "Replies per thread", `SELECT replies::text AS replies, threads FROM mm_replies_per_thread_histogram WHERE `+src+` ORDER BY mm_replies_per_thread_histogram.replies LIMIT 200`), 12, 8)
	b.add(pgTablePanel(ds, dsType, "Posts by type", `SELECT * FROM mm_posts_by_type WHERE `+src), 12, 8)
	b.add(pgTablePanel(ds, dsType, "Top posters", `SELECT * FROM mm_posts_per_user WHERE `+src+` LIMIT 100`), 12, 8)
	b.add(pgTablePanel(ds, dsType, "Files by extension", `SELECT extension, files, bytes, posts FROM mm_files_by_extension WHERE `+src+` ORDER BY files DESC`), 12, 8)

	b.row("ABAC and permissions (${source})")
	b.add(pgTablePanel(ds, dsType, "Access control policies", `SELECT * FROM mm_abac_access_control_policies WHERE `+src), 24, 8)
	b.add(pgTablePanel(ds, dsType, "Policy channels", `SELECT * FROM mm_abac_policy_channels WHERE `+src), 12, 8)
	b.add(pgTablePanel(ds, dsType, "Policy channel members", `SELECT * FROM mm_abac_policy_channel_members WHERE `+src), 12, 8)
	b.add(pgTablePanel(ds, dsType, "Property fields", `SELECT * FROM mm_abac_property_fields WHERE `+src), 12, 8)
	b.add(pgTablePanel(ds, dsType, "Property value counts", `SELECT * FROM mm_abac_property_value_counts WHERE `+src), 12, 8)
	b.add(pgTablePanel(ds, dsType, "Schemes", `SELECT * FROM mm_permissions_schemes WHERE `+src), 24, 8)

	b.row("Database health (${source})")
	b.add(pgTablePanel(ds, dsType, "Largest tables", `SELECT db_instance, relname, n_live_tup, n_dead_tup, total_bytes, index_bytes, seq_scan, idx_scan FROM mm_health_pg_stat_user_tables WHERE `+src+` ORDER BY total_bytes DESC LIMIT 50`), 24, 10)
	b.add(pgTablePanel(ds, dsType, "Top statements (pg_stat_statements)", `SELECT * FROM mm_health_pg_stat_statements WHERE `+src+` LIMIT 200`), 24, 10)
	b.add(pgTablePanel(ds, dsType, "Performance Insights top SQL", `SELECT instance, grp, id, total_load, statement FROM pi_top_sql ORDER BY total_load DESC`), 24, 10)

	templating := []any{map[string]any{
		"name": "source", "label": "Summary", "type": "query",
		"datasource": map[string]any{"type": dsType, "uid": ds},
		"query":      "SELECT source FROM mm_sources ORDER BY generated_at DESC",
		"definition": "SELECT source FROM mm_sources ORDER BY generated_at DESC",
		"refresh":    1, "includeAll": false, "multi": false,
	}}
	return newDashboard("lt-export-mattermost", "Mattermost summary", []string{"loadtest", "export", "mattermost"}, from, to, b.panels, templating)
}
