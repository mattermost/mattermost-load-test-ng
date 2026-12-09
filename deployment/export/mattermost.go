// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lib/pq"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	mmStatementTimeout = "10min"
	// mmTopStatements is how many pg_stat_statements rows are kept.
	mmTopStatements = 200
)

// mattermostDBEngine returns the database engine Mattermost uses:
// "postgres", "mysql" or the external driver name.
func mattermostDBEngine(cfg *deployment.Config) string {
	if cfg.TerraformDBSettings.InstanceCount == 0 && cfg.ExternalDBSettings.DataSource != "" {
		return cfg.ExternalDBSettings.DriverName
	}
	switch cfg.TerraformDBSettings.InstanceEngine {
	case "aurora-postgresql":
		return "postgres"
	case "aurora-mysql":
		return "mysql"
	default:
		return cfg.TerraformDBSettings.InstanceEngine
	}
}

// dbTarget is a database instance to query.
type dbTarget struct {
	// Name labels the instance in file names (DB identifier or host).
	Name   string
	Writer bool
	DSN    string
}

// dbTargets returns the writer and readers of the Mattermost database.
func dbTargets(env *Env) ([]dbTarget, error) {
	cfg := env.Config
	if env.Output.HasDB() {
		var targets []dbTarget
		for _, inst := range env.Output.DBCluster.Instances {
			u := url.URL{
				Scheme:   "postgres",
				User:     url.UserPassword(cfg.TerraformDBSettings.UserName, cfg.TerraformDBSettings.Password),
				Host:     net.JoinHostPort(inst.Endpoint, "5432"),
				Path:     "/" + cfg.DBName(),
				RawQuery: "sslmode=disable&connect_timeout=30",
			}
			name := inst.DBIdentifier
			if name == "" {
				name = inst.Endpoint
			}
			targets = append(targets, dbTarget{Name: name, Writer: inst.IsWriter, DSN: u.String()})
		}
		sort.SliceStable(targets, func(i, j int) bool { return targets[i].Writer && !targets[j].Writer })
		if len(targets) == 0 {
			return nil, errors.New("the database cluster has no instances")
		}
		return targets, nil
	}

	ext := cfg.ExternalDBSettings
	if ext.DataSource == "" {
		return nil, errors.New("the deployment has no database")
	}
	targets := []dbTarget{{Name: dsnHost(ext.DataSource), Writer: true, DSN: ext.DataSource}}
	for _, dsn := range ext.DataSourceReplicas {
		targets = append(targets, dbTarget{Name: dsnHost(dsn), DSN: dsn})
	}
	return targets, nil
}

// dsnHost returns the host of a postgres URL DSN, for labelling.
func dsnHost(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "db"
	}
	return u.Hostname()
}

// mmDB is a connection to one database instance through the SSH jump host.
type mmDB struct {
	target dbTarget
	db     *sql.DB
	conn   *sql.Conn
}

func openMMDB(ctx context.Context, sshc *ssh.Client, target dbTarget) (*mmDB, error) {
	connector, err := pq.NewConnector(target.DSN)
	if err != nil {
		return nil, fmt.Errorf("invalid DSN for %s: %w", target.Name, err)
	}
	connector.Dialer(ssh.Dialer{Client: sshc})
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)

	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to connect to %s: %w", target.Name, err)
	}
	for _, stmt := range []string{
		"SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY",
		"SET statement_timeout = '" + mmStatementTimeout + "'",
		"SET application_name = 'ltctl-results-export'",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			conn.Close()
			db.Close()
			return nil, fmt.Errorf("failed to configure the session on %s: %w", target.Name, err)
		}
	}
	return &mmDB{target: target, db: db, conn: conn}, nil
}

func (m *mmDB) Close() {
	m.conn.Close()
	m.db.Close()
}

// tables returns the set of tables (lowercase) in the current schema.
func (m *mmDB) tables(ctx context.Context) (map[string]bool, error) {
	rows, err := m.conn.QueryContext(ctx, `SELECT lower(table_name) FROM information_schema.tables WHERE table_schema = current_schema()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		set[name] = true
	}
	return set, rows.Err()
}

func (m *mmDB) scalar(ctx context.Context, query string, args ...any) (any, error) {
	var v any
	if err := m.conn.QueryRowContext(ctx, query, args...).Scan(&v); err != nil {
		return nil, err
	}
	return normalizeValue(v), nil
}

// queryCSV runs query and writes the result, with a header row, as CSV.
// It returns the number of data rows.
func (m *mmDB) queryCSV(ctx context.Context, out Output, name, query string, args ...any) (int, error) {
	rows, err := m.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(cols); err != nil {
		return 0, err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	record := make([]string, len(cols))
	n := 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return n, err
		}
		for i, v := range vals {
			record[i] = formatValue(v)
		}
		if err := w.Write(record); err != nil {
			return n, err
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return n, err
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return n, err
	}
	if _, err := out.Put(ctx, name, &buf); err != nil {
		return n, err
	}
	return n, nil
}

func normalizeValue(v any) any {
	switch t := v.(type) {
	case []byte:
		s := string(t)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
		return s
	case time.Time:
		return t.UTC().Format(time.RFC3339Nano)
	default:
		return v
	}
}

func formatValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(t)
	case string:
		return t
	case time.Time:
		return t.UTC().Format(time.RFC3339Nano)
	case bool:
		return strconv.FormatBool(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}

// mmQuery is one summary query written to a CSV file.
type mmQuery struct {
	name   string
	tables []string
	sql    string
	// exact is used instead of sql with --exact-counts.
	exact string
}

// mmScalar is one value of summary.json.
type mmScalar struct {
	key    string
	tables []string
	sql    string
}

// bigTables are counted from pg_class.reltuples unless --exact-counts is set.
var bigTables = []string{"posts", "reactions", "fileinfo", "channelmembers", "threads", "threadmemberships", "preferences", "status", "sessions", "drafts"}

var mmScalars = []mmScalar{
	{"users_total", []string{"users"}, `SELECT count(*) FROM users`},
	{"users_active", []string{"users"}, `SELECT count(*) FROM users WHERE deleteat = 0`},
	{"users_deleted", []string{"users"}, `SELECT count(*) FROM users WHERE deleteat <> 0`},
	{"users_guests", []string{"users"}, `SELECT count(*) FROM users WHERE deleteat = 0 AND roles LIKE '%system_guest%'`},
	{"users_system_admins", []string{"users"}, `SELECT count(*) FROM users WHERE deleteat = 0 AND roles LIKE '%system_admin%'`},
	{"bots", []string{"bots"}, `SELECT count(*) FROM bots WHERE deleteat = 0`},
	{"teams_total", []string{"teams"}, `SELECT count(*) FROM teams`},
	{"teams_active", []string{"teams"}, `SELECT count(*) FROM teams WHERE deleteat = 0`},
	{"team_members_active", []string{"teammembers"}, `SELECT count(*) FROM teammembers WHERE deleteat = 0`},
	{"channels_total", []string{"channels"}, `SELECT count(*) FROM channels`},
	{"channels_archived", []string{"channels"}, `SELECT count(*) FROM channels WHERE deleteat <> 0`},
	{"channels_open", []string{"channels"}, `SELECT count(*) FROM channels WHERE deleteat = 0 AND type = 'O'`},
	{"channels_private", []string{"channels"}, `SELECT count(*) FROM channels WHERE deleteat = 0 AND type = 'P'`},
	{"channels_direct", []string{"channels"}, `SELECT count(*) FROM channels WHERE type = 'D'`},
	{"channels_group", []string{"channels"}, `SELECT count(*) FROM channels WHERE type = 'G'`},
	{"channels_group_constrained", []string{"channels"}, `SELECT count(*) FROM channels WHERE deleteat = 0 AND groupconstrained`},
	{"posts_from_channel_counters", []string{"channels"}, `SELECT coalesce(sum(totalmsgcount), 0) FROM channels`},
	{"root_posts_from_channel_counters", []string{"channels"}, `SELECT coalesce(sum(totalmsgcountroot), 0) FROM channels`},
	{"posts_with_files", []string{"fileinfo"}, `SELECT count(DISTINCT postid) FROM fileinfo WHERE deleteat = 0 AND postid <> ''`},
	{"file_infos_active", []string{"fileinfo"}, `SELECT count(*) FROM fileinfo WHERE deleteat = 0`},
	{"file_bytes_active", []string{"fileinfo"}, `SELECT coalesce(sum(size), 0) FROM fileinfo WHERE deleteat = 0`},
	{"threads_with_replies", []string{"threads"}, `SELECT count(*) FROM threads WHERE replycount > 0`},
	{"custom_emoji", []string{"emoji"}, `SELECT count(*) FROM emoji WHERE deleteat = 0`},
	{"user_groups", []string{"usergroups"}, `SELECT count(*) FROM usergroups WHERE deleteat = 0`},
	{"group_members", []string{"groupmembers"}, `SELECT count(*) FROM groupmembers WHERE deleteat = 0`},
	{"scheduled_posts", []string{"scheduledposts"}, `SELECT count(*) FROM scheduledposts`},
	{"channel_bookmarks", []string{"channelbookmarks"}, `SELECT count(*) FROM channelbookmarks WHERE deleteat = 0`},
	{"incoming_webhooks", []string{"incomingwebhooks"}, `SELECT count(*) FROM incomingwebhooks WHERE deleteat = 0`},
	{"outgoing_webhooks", []string{"outgoingwebhooks"}, `SELECT count(*) FROM outgoingwebhooks WHERE deleteat = 0`},
	{"access_control_policies", []string{"accesscontrolpolicies"}, `SELECT count(*) FROM accesscontrolpolicies`},
	{"property_fields", []string{"propertyfields"}, `SELECT count(*) FROM propertyfields WHERE deleteat = 0`},
	{"property_values", []string{"propertyvalues"}, `SELECT count(*) FROM propertyvalues WHERE deleteat = 0`},
	{"roles", []string{"roles"}, `SELECT count(*) FROM roles WHERE deleteat = 0`},
	{"schemes", []string{"schemes"}, `SELECT count(*) FROM schemes WHERE deleteat = 0`},
	{"database_bytes", nil, `SELECT pg_database_size(current_database())`},
}

// mmExactScalars replace the reltuples estimates with --exact-counts.
var mmExactScalars = []mmScalar{
	{"posts_total", []string{"posts"}, `SELECT count(*) FROM posts`},
	{"posts_active", []string{"posts"}, `SELECT count(*) FROM posts WHERE deleteat = 0`},
	{"posts_root", []string{"posts"}, `SELECT count(*) FROM posts WHERE deleteat = 0 AND rootid = ''`},
	{"posts_replies", []string{"posts"}, `SELECT count(*) FROM posts WHERE deleteat = 0 AND rootid <> ''`},
	{"reactions", []string{"reactions"}, `SELECT count(*) FROM reactions WHERE deleteat = 0`},
	{"channel_members", []string{"channelmembers"}, `SELECT count(*) FROM channelmembers`},
	{"threads", []string{"threads"}, `SELECT count(*) FROM threads`},
	{"thread_memberships", []string{"threadmemberships"}, `SELECT count(*) FROM threadmemberships`},
	{"drafts", []string{"drafts"}, `SELECT count(*) FROM drafts WHERE deleteat = 0`},
}

var mmQueries = []mmQuery{
	{name: "teams.csv", tables: []string{"teams"}, sql: `
SELECT t.id, t.name, t.displayname, t.type, t.deleteat, t.groupconstrained, t.schemeid,
       (SELECT count(*) FROM teammembers tm WHERE tm.teamid = t.id AND tm.deleteat = 0) AS members,
       (SELECT count(*) FROM teammembers tm WHERE tm.teamid = t.id AND tm.deleteat = 0 AND tm.schemeguest) AS guests,
       (SELECT count(*) FROM channels c WHERE c.teamid = t.id AND c.deleteat = 0) AS channels
FROM teams t ORDER BY members DESC`},
	{name: "users_by_status.csv", tables: []string{"users"}, sql: `
SELECT CASE WHEN deleteat <> 0 THEN 'deleted'
            WHEN roles LIKE '%system_guest%' THEN 'guest'
            WHEN roles LIKE '%system_admin%' THEN 'system_admin'
            ELSE 'user' END AS kind,
       count(*) AS users
FROM users GROUP BY 1 ORDER BY 1`},
	{name: "users_by_auth_service.csv", tables: []string{"users"}, sql: `
SELECT coalesce(nullif(authservice, ''), 'email') AS auth_service, count(*) AS users
FROM users WHERE deleteat = 0 GROUP BY 1 ORDER BY 2 DESC`},
	{name: "channels_by_type.csv", tables: []string{"channels"}, sql: `
SELECT type, deleteat <> 0 AS archived, count(*) AS channels,
       coalesce(sum(totalmsgcount), 0) AS posts, coalesce(sum(totalmsgcountroot), 0) AS root_posts
FROM channels GROUP BY 1, 2 ORDER BY 1, 2`},
	// Posts per channel, from the channel counters (no posts scan).
	{name: "posts_per_channel.csv", tables: []string{"channels"}, sql: `
SELECT c.id, c.teamid, t.name AS team_name, c.name, c.displayname, c.type, c.deleteat,
       c.totalmsgcount AS posts, c.totalmsgcountroot AS root_posts, c.lastpostat,
       c.groupconstrained, c.schemeid
FROM channels c LEFT JOIN teams t ON t.id = c.teamid
WHERE c.type IN ('O', 'P')
ORDER BY c.totalmsgcount DESC`},
	{name: "members_per_channel.csv", tables: []string{"channels", "channelmembers"}, sql: `
SELECT c.id, c.teamid, c.name, c.displayname, c.type, c.deleteat,
       count(cm.userid) AS members,
       count(cm.userid) FILTER (WHERE cm.schemeadmin) AS admins,
       count(cm.userid) FILTER (WHERE cm.schemeguest) AS guests
FROM channels c LEFT JOIN channelmembers cm ON cm.channelid = c.id
WHERE c.type IN ('O', 'P')
GROUP BY c.id ORDER BY members DESC`},
	{name: "members_per_team.csv", tables: []string{"teams", "teammembers"}, sql: `
SELECT t.id, t.name, t.displayname,
       count(tm.userid) FILTER (WHERE tm.deleteat = 0) AS members,
       count(tm.userid) FILTER (WHERE tm.deleteat = 0 AND tm.schemeadmin) AS admins,
       count(tm.userid) FILTER (WHERE tm.deleteat = 0 AND tm.schemeguest) AS guests,
       count(tm.userid) FILTER (WHERE tm.deleteat <> 0) AS left_members
FROM teams t LEFT JOIN teammembers tm ON tm.teamid = t.id
GROUP BY t.id ORDER BY members DESC`},
	{name: "teams_per_user_histogram.csv", tables: []string{"teammembers"}, sql: `
SELECT teams, count(*) AS users FROM (
  SELECT userid, count(*) AS teams FROM teammembers WHERE deleteat = 0 GROUP BY userid
) x GROUP BY teams ORDER BY teams`},
	{name: "channels_per_user_histogram.csv", tables: []string{"channelmembers"}, sql: `
SELECT channels, count(*) AS users FROM (
  SELECT userid, count(*) AS channels FROM channelmembers GROUP BY userid
) x GROUP BY channels ORDER BY channels`},
	{name: "channel_member_count_histogram.csv", tables: []string{"channelmembers"}, sql: `
SELECT width_bucket(members, ARRAY[1,2,5,10,20,50,100,200,500,1000,2000,5000,10000,20000,50000,100000]) AS bucket,
       min(members) AS min_members, max(members) AS max_members, count(*) AS channels
FROM (SELECT channelid, count(*) AS members FROM channelmembers GROUP BY channelid) x
GROUP BY 1 ORDER BY 1`},
	{name: "replies_per_thread_histogram.csv", tables: []string{"threads"}, sql: `
SELECT replycount AS replies, count(*) AS threads FROM threads GROUP BY 1 ORDER BY 1`},
	{name: "participants_per_thread_histogram.csv", tables: []string{"threads"}, sql: `
SELECT coalesce(jsonb_array_length(participants::jsonb), 0) AS participants, count(*) AS threads
FROM threads GROUP BY 1 ORDER BY 1`},
	// Posts per user: a 1% block sample unless --exact-counts.
	{name: "posts_per_user.csv", tables: []string{"posts", "users"}, sql: `
SELECT p.userid, u.username, count(*) * 100 AS posts_estimate, true AS sampled
FROM posts p TABLESAMPLE SYSTEM (1) LEFT JOIN users u ON u.id = p.userid
WHERE p.deleteat = 0 GROUP BY p.userid, u.username ORDER BY 3 DESC`,
		exact: `
SELECT p.userid, u.username, count(*) AS posts, false AS sampled
FROM posts p LEFT JOIN users u ON u.id = p.userid
WHERE p.deleteat = 0 GROUP BY p.userid, u.username ORDER BY 3 DESC`},
	{name: "posts_by_type.csv", tables: []string{"posts"}, sql: `
SELECT coalesce(nullif(type, ''), 'default') AS type, count(*) * 100 AS posts_estimate, true AS sampled
FROM posts TABLESAMPLE SYSTEM (1) WHERE deleteat = 0 GROUP BY 1 ORDER BY 2 DESC`,
		exact: `
SELECT coalesce(nullif(type, ''), 'default') AS type, count(*) AS posts, false AS sampled
FROM posts WHERE deleteat = 0 GROUP BY 1 ORDER BY 2 DESC`},
	{name: "posts_per_day.csv", tables: []string{"posts"}, sql: `
SELECT to_char(to_timestamp(createat / 1000) AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day, count(*) * 100 AS posts_estimate, true AS sampled
FROM posts TABLESAMPLE SYSTEM (1) GROUP BY 1 ORDER BY 1`,
		exact: `
SELECT to_char(to_timestamp(createat / 1000) AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day, count(*) AS posts, false AS sampled
FROM posts GROUP BY 1 ORDER BY 1`},
	{name: "files_by_extension.csv", tables: []string{"fileinfo"}, sql: `
SELECT lower(extension) AS extension, count(*) AS files, coalesce(sum(size), 0) AS bytes,
       count(DISTINCT postid) AS posts
FROM fileinfo WHERE deleteat = 0 GROUP BY 1 ORDER BY 2 DESC`},
	{name: "posts_with_files_per_channel.csv", tables: []string{"fileinfo"}, sql: `
SELECT channelid, count(DISTINCT postid) AS posts_with_files, count(*) AS files, coalesce(sum(size), 0) AS bytes
FROM fileinfo WHERE deleteat = 0 AND postid <> '' GROUP BY channelid ORDER BY 2 DESC`},
	{name: "reactions_by_emoji.csv", tables: []string{"reactions"}, sql: `
SELECT emojiname, count(*) AS reactions FROM reactions WHERE deleteat = 0 GROUP BY 1 ORDER BY 2 DESC LIMIT 1000`},
	{name: "custom_emoji.csv", tables: []string{"emoji"}, sql: `
SELECT id, name, creatorid, createat, deleteat FROM emoji ORDER BY createat`},
	{name: "user_groups.csv", tables: []string{"usergroups"}, sql: `
SELECT g.id, g.name, g.displayname, g.source, g.allowreference, g.deleteat,
       (SELECT count(*) FROM groupmembers gm WHERE gm.groupid = g.id AND gm.deleteat = 0) AS members
FROM usergroups g ORDER BY members DESC`},
	{name: "group_syncables.csv", tables: []string{"groupteams", "groupchannels"}, sql: `
SELECT 'team' AS kind, groupid, teamid AS syncable_id, autoadd, schemeadmin, deleteat FROM groupteams
UNION ALL
SELECT 'channel', groupid, channelid, autoadd, schemeadmin, deleteat FROM groupchannels`},
	{name: "drafts_per_channel.csv", tables: []string{"drafts"}, sql: `
SELECT channelid, count(*) AS drafts FROM drafts WHERE deleteat = 0 GROUP BY 1 ORDER BY 2 DESC LIMIT 1000`},
	{name: "scheduled_posts_per_channel.csv", tables: []string{"scheduledposts"}, sql: `
SELECT channelid, count(*) AS scheduled_posts, count(*) FILTER (WHERE errorcode <> '') AS failed
FROM scheduledposts GROUP BY 1 ORDER BY 2 DESC`},
	{name: "bookmarks_per_channel.csv", tables: []string{"channelbookmarks"}, sql: `
SELECT channelid, type, count(*) AS bookmarks FROM channelbookmarks WHERE deleteat = 0 GROUP BY 1, 2 ORDER BY 3 DESC`},
	// ABAC.
	{name: "abac/access_control_policies.csv", tables: []string{"accesscontrolpolicies"}, sql: `
SELECT * FROM accesscontrolpolicies ORDER BY type, name`},
	// Channel policies share the channel's id; parents are imported by them.
	{name: "abac/policy_channels.csv", tables: []string{"accesscontrolpolicies", "channels"}, sql: `
SELECT p.id AS policy_id, p.name AS policy_name, p.type AS policy_type, p.active,
       c.id AS channel_id, c.teamid, c.name AS channel_name, c.displayname AS channel_displayname,
       c.type AS channel_type, c.deleteat AS channel_deleteat
FROM accesscontrolpolicies p LEFT JOIN channels c ON c.id = p.id
ORDER BY p.type, p.name`},
	{name: "abac/policy_channel_members.csv", tables: []string{"accesscontrolpolicies", "channelmembers"}, sql: `
SELECT p.id AS policy_id, p.name AS policy_name, p.type, count(cm.userid) AS members,
       count(cm.userid) FILTER (WHERE cm.schemeadmin) AS admins
FROM accesscontrolpolicies p JOIN channelmembers cm ON cm.channelid = p.id
GROUP BY p.id, p.name, p.type ORDER BY members DESC`},
	{name: "abac/property_groups.csv", tables: []string{"propertygroups"}, sql: `
SELECT * FROM propertygroups ORDER BY name`},
	{name: "abac/property_fields.csv", tables: []string{"propertyfields"}, sql: `
SELECT * FROM propertyfields ORDER BY groupid, name`},
	{name: "abac/property_value_counts.csv", tables: []string{"propertyvalues", "propertyfields"}, sql: `
SELECT v.groupid, v.fieldid, f.name AS field_name, f.type AS field_type, v.targettype,
       count(*) AS values_count, count(DISTINCT v.targetid) AS targets,
       count(DISTINCT v.value::text) AS distinct_values
FROM propertyvalues v LEFT JOIN propertyfields f ON f.id = v.fieldid
WHERE v.deleteat = 0
GROUP BY v.groupid, v.fieldid, f.name, f.type, v.targettype ORDER BY values_count DESC`},
	{name: "abac/property_value_distribution.csv", tables: []string{"propertyvalues", "propertyfields"}, sql: `
SELECT v.fieldid, f.name AS field_name, v.value::text AS value, count(*) AS targets
FROM propertyvalues v LEFT JOIN propertyfields f ON f.id = v.fieldid
WHERE v.deleteat = 0
GROUP BY v.fieldid, f.name, v.value::text
ORDER BY v.fieldid, targets DESC`},
	// Permissions.
	{name: "permissions/roles.csv", tables: []string{"roles"}, sql: `SELECT * FROM roles ORDER BY name`},
	{name: "permissions/schemes.csv", tables: []string{"schemes"}, sql: `SELECT * FROM schemes ORDER BY name`},
	{name: "permissions/team_schemes.csv", tables: []string{"teams"}, sql: `
SELECT id, name, displayname, schemeid FROM teams WHERE coalesce(schemeid, '') <> '' ORDER BY name`},
	{name: "permissions/channel_schemes.csv", tables: []string{"channels"}, sql: `
SELECT id, teamid, name, displayname, type, schemeid FROM channels WHERE coalesce(schemeid, '') <> '' ORDER BY name`},
	{name: "permissions/channel_moderation.csv", tables: []string{"schemes"}, sql: `
SELECT id, name, scope, defaultchannelguestrole, defaultchanneluserrole, defaultchanneladminrole
FROM schemes WHERE scope = 'channel' AND deleteat = 0 ORDER BY name`},
	{name: "plugins.csv", tables: []string{"pluginkeyvaluestore"}, sql: `
SELECT pluginid, count(*) AS keys, coalesce(sum(length(pvalue)), 0) AS bytes FROM pluginkeyvaluestore GROUP BY 1 ORDER BY 2 DESC`},
	{name: "systems.csv", tables: []string{"systems"}, sql: `SELECT name, value FROM systems ORDER BY name`},
	{name: "migrations.csv", tables: []string{"db_migrations"}, sql: `SELECT * FROM db_migrations ORDER BY version`},
}

// mmHealthQueries run on every instance.
var mmHealthQueries = []mmQuery{
	{name: "pg_stat_user_tables.csv", sql: `
SELECT s.*, pg_total_relation_size(s.relid) AS total_bytes, pg_relation_size(s.relid) AS table_bytes,
       pg_indexes_size(s.relid) AS index_bytes, c.reltuples::bigint AS reltuples
FROM pg_stat_user_tables s JOIN pg_class c ON c.oid = s.relid
ORDER BY total_bytes DESC`},
	{name: "pg_stat_user_indexes.csv", sql: `
SELECT s.*, pg_relation_size(s.indexrelid) AS index_bytes, i.indexdef
FROM pg_stat_user_indexes s JOIN pg_indexes i ON i.schemaname = s.schemaname AND i.indexname = s.indexrelname
ORDER BY index_bytes DESC`},
	{name: "pg_statio_user_tables.csv", sql: `SELECT * FROM pg_statio_user_tables ORDER BY relname`},
	{name: "pg_stat_database.csv", sql: `SELECT * FROM pg_stat_database WHERE datname = current_database()`},
	{name: "pg_settings.csv", sql: `SELECT name, setting, unit, source, boot_val, reset_val FROM pg_settings ORDER BY name`},
	{name: "pg_stat_activity.csv", sql: `
SELECT state, wait_event_type, wait_event, backend_type, count(*) AS connections
FROM pg_stat_activity GROUP BY 1, 2, 3, 4 ORDER BY 5 DESC`},
}

// mmSummary is written as summary.json.
type mmSummary struct {
	GeneratedAt       time.Time         `json:"generated_at"`
	MattermostVersion string            `json:"mattermost_version,omitempty"`
	PostgresVersion   string            `json:"postgres_version,omitempty"`
	Instance          string            `json:"instance"`
	ExactCounts       bool              `json:"exact_counts"`
	Totals            map[string]any    `json:"totals"`
	Estimates         map[string]any    `json:"estimates,omitempty"`
	Files             map[string]int    `json:"files"`
	Skipped           map[string]string `json:"skipped,omitempty"`
	Errors            map[string]string `json:"errors,omitempty"`
	Instances         []string          `json:"instances"`
}

// exportMattermostSummary writes summary CSVs and summary.json from a reader
// (the writer if there is none), and DB health data from every instance.
// It returns the Mattermost version.
func exportMattermostSummary(ctx context.Context, env *Env, out Output) (string, error) {
	if env.SSHAgent == nil {
		return "", errors.New("no SSH agent available (SSH_AUTH_SOCK)")
	}
	targets, err := dbTargets(env)
	if err != nil {
		return "", err
	}
	jump, err := env.Output.JumpHost()
	if err != nil {
		return "", err
	}
	sshc, err := env.SSHAgent.NewClient(env.Output.AMIUser, jump.GetConnectionIP())
	if err != nil {
		return "", fmt.Errorf("failed to connect to the jump host %s: %w", jump.GetConnectionIP(), err)
	}
	defer sshc.Close()

	// Data queries on a reader, so the writer is not loaded.
	dataTarget := targets[0]
	for _, tg := range targets {
		if !tg.Writer {
			dataTarget = tg
			break
		}
	}

	summary := &mmSummary{
		GeneratedAt: time.Now().UTC(),
		Instance:    dataTarget.Name,
		ExactCounts: env.ExactCounts,
		Totals:      map[string]any{},
		Estimates:   map[string]any{},
		Files:       map[string]int{},
		Skipped:     map[string]string{},
		Errors:      map[string]string{},
	}
	for _, tg := range targets {
		summary.Instances = append(summary.Instances, tg.Name)
	}

	var (
		wg      sync.WaitGroup
		mut     sync.Mutex
		healthE []string
	)
	for _, tg := range targets {
		wg.Add(1)
		go func(tg dbTarget) {
			defer wg.Done()
			errs := exportDBHealth(ctx, sshc, tg, prefixedOutput{out: out, prefix: "health/" + safeName(tg.Name)})
			mut.Lock()
			for k, v := range errs {
				healthE = append(healthE, tg.Name+"/"+k)
				summary.Errors["health/"+safeName(tg.Name)+"/"+k] = v
			}
			mut.Unlock()
		}(tg)
	}

	dataErr := exportMMData(ctx, env, sshc, dataTarget, out, summary, &mut)
	wg.Wait()

	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return summary.MattermostVersion, err
	}
	if err := putBytes(ctx, out, "summary.json", data); err != nil {
		return summary.MattermostVersion, err
	}

	if dataErr != nil {
		return summary.MattermostVersion, dataErr
	}
	if len(summary.Errors) > 0 {
		keys := make([]string, 0, len(summary.Errors))
		for k := range summary.Errors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return summary.MattermostVersion, partialError{fmt.Errorf("%d queries failed: %s", len(keys), strings.Join(keys, ", "))}
	}
	return summary.MattermostVersion, nil
}

func exportMMData(ctx context.Context, env *Env, sshc *ssh.Client, target dbTarget, out Output, summary *mmSummary, mut *sync.Mutex) error {
	db, err := openMMDB(ctx, sshc, target)
	if err != nil {
		return err
	}
	defer db.Close()

	setErr := func(key string, err error) {
		mlog.Warn("Mattermost summary query failed", mlog.String("query", key), mlog.Err(err))
		mut.Lock()
		summary.Errors[key] = err.Error()
		mut.Unlock()
	}

	tables, err := db.tables(ctx)
	if err != nil {
		return fmt.Errorf("failed to list tables: %w", err)
	}
	if !tables["posts"] || !tables["users"] {
		return errors.New("the database has no Mattermost schema (posts and users tables are missing)")
	}
	missing := func(need []string) string {
		for _, tb := range need {
			if !tables[tb] {
				return tb
			}
		}
		return ""
	}

	if v, err := db.scalar(ctx, `SELECT value FROM systems WHERE name = 'Version'`); err == nil {
		summary.MattermostVersion = fmt.Sprint(v)
	} else {
		setErr("mattermost_version", err)
	}
	if v, err := db.scalar(ctx, `SHOW server_version`); err == nil {
		summary.PostgresVersion = fmt.Sprint(v)
	}

	scalars := mmScalars
	if env.ExactCounts {
		scalars = append(append([]mmScalar{}, mmScalars...), mmExactScalars...)
	}
	for _, s := range scalars {
		if tb := missing(s.tables); tb != "" {
			summary.Skipped[s.key] = "table " + tb + " does not exist"
			continue
		}
		v, err := db.scalar(ctx, s.sql)
		if err != nil {
			setErr(s.key, err)
			continue
		}
		summary.Totals[s.key] = v
	}

	// Row estimates of the big tables (exact counts with --exact-counts).
	rows, err := db.conn.QueryContext(ctx, `SELECT relname, reltuples::bigint FROM pg_class WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace AND relname = ANY($1)`, pq.Array(bigTables))
	if err != nil {
		setErr("reltuples", err)
	} else {
		for rows.Next() {
			var name string
			var n int64
			if err := rows.Scan(&name, &n); err != nil {
				setErr("reltuples", err)
				break
			}
			if n < 0 {
				// Never analyzed.
				summary.Estimates[name+"_rows"] = nil
				continue
			}
			summary.Estimates[name+"_rows"] = n
		}
		rows.Close()
	}

	for _, q := range mmQueries {
		if tb := missing(q.tables); tb != "" {
			summary.Skipped[q.name] = "table " + tb + " does not exist"
			continue
		}
		query := q.sql
		if env.ExactCounts && q.exact != "" {
			query = q.exact
		}
		n, err := db.queryCSV(ctx, out, q.name, query)
		if err != nil {
			setErr(q.name, err)
			continue
		}
		summary.Files[q.name] = n
	}
	return ctx.Err()
}

// exportDBHealth writes the health data of one instance. It returns the
// failed queries.
func exportDBHealth(ctx context.Context, sshc *ssh.Client, target dbTarget, out Output) map[string]string {
	errs := map[string]string{}
	db, err := openMMDB(ctx, sshc, target)
	if err != nil {
		errs["connect"] = err.Error()
		return errs
	}
	defer db.Close()

	for _, q := range mmHealthQueries {
		if _, err := db.queryCSV(ctx, out, q.name, q.sql); err != nil {
			errs[q.name] = err.Error()
		}
	}

	var hasPSS bool
	if v, err := db.scalar(ctx, `SELECT count(*) FROM pg_extension WHERE extname = 'pg_stat_statements'`); err == nil {
		hasPSS = v != int64(0)
	}
	if hasPSS {
		q := fmt.Sprintf(`SELECT s.*, d.datname FROM pg_stat_statements s LEFT JOIN pg_database d ON d.oid = s.dbid ORDER BY s.total_exec_time DESC LIMIT %d`, mmTopStatements)
		if _, err := db.queryCSV(ctx, out, "pg_stat_statements.csv", q); err != nil {
			// PostgreSQL < 13 names the column total_time.
			q = strings.Replace(q, "total_exec_time", "total_time", 1)
			if _, err2 := db.queryCSV(ctx, out, "pg_stat_statements.csv", q); err2 != nil {
				errs["pg_stat_statements.csv"] = err.Error()
			}
		}
	}
	return errs
}
