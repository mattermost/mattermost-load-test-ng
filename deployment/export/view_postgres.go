// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// pgTable accumulates the rows of one viewer table from several CSV files.
type pgTable struct {
	name    string
	columns []string
	colIdx  map[string]int
	rows    [][]string
}

func newPGTable(name string, fixed ...string) *pgTable {
	t := &pgTable{name: name, colIdx: map[string]int{}}
	for _, c := range fixed {
		t.addColumn(c)
	}
	return t
}

func (t *pgTable) addColumn(c string) int {
	if i, ok := t.colIdx[c]; ok {
		return i
	}
	t.colIdx[c] = len(t.columns)
	t.columns = append(t.columns, c)
	return len(t.columns) - 1
}

// addRow adds a row given as column -> value. New columns are added in name
// order, so the table layout is deterministic.
func (t *pgTable) addRow(values map[string]string) {
	var newCols []string
	for c := range values {
		if _, ok := t.colIdx[c]; !ok {
			newCols = append(newCols, c)
		}
	}
	sort.Strings(newCols)
	for _, c := range newCols {
		t.addColumn(c)
	}
	row := make([]string, len(t.columns))
	for c, v := range values {
		row[t.colIdx[c]] = v
	}
	t.rows = append(t.rows, row)
}

// addCSV adds the rows of a CSV file (with a header), with extra constant
// columns.
func (t *pgTable) addCSV(r io.Reader, extra map[string]string) error {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	// Columns in the file's order.
	// A CSV column named like an extra one (e.g. "source") keeps its data
	// under a "csv_" prefix instead of overwriting the extra value.
	cols := make([]string, len(header))
	for i, c := range header {
		cols[i] = strings.ToLower(c)
		if _, clash := extra[cols[i]]; clash {
			cols[i] = "csv_" + cols[i]
		}
		t.addColumn(cols[i])
	}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		vals := make(map[string]string, len(header)+len(extra))
		for k, v := range extra {
			vals[k] = v
		}
		for i, c := range cols {
			if i < len(rec) {
				vals[c] = rec[i]
			}
		}
		t.addRow(vals)
	}
}

var (
	intRe     = regexp.MustCompile(`^-?[0-9]+$`)
	pgIdentRe = regexp.MustCompile(`[^a-z0-9_]+`)
)

// columnTypes infers a PostgreSQL type for every column from its values.
func (t *pgTable) columnTypes() []string {
	types := make([]string, len(t.columns))
	for i := range t.columns {
		isInt, isFloat, isBool, seen := true, true, true, false
		for _, row := range t.rows {
			if i >= len(row) || row[i] == "" {
				continue
			}
			v := row[i]
			seen = true
			if isInt && (!intRe.MatchString(v) || !fitsInt64(v)) {
				isInt = false
			}
			if isFloat {
				if f, err := strconv.ParseFloat(v, 64); err != nil || f != f {
					isFloat = false
				}
			}
			if isBool && v != "true" && v != "false" {
				isBool = false
			}
		}
		switch {
		case !seen:
			types[i] = "text"
		case isInt:
			types[i] = "bigint"
		case isFloat:
			types[i] = "double precision"
		case isBool:
			types[i] = "boolean"
		default:
			types[i] = "text"
		}
	}
	return types
}

func fitsInt64(s string) bool {
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

func pgIdent(s string) string {
	s = pgIdentRe.ReplaceAllString(strings.ToLower(s), "_")
	s = strings.Trim(s, "_")
	if s == "" {
		s = "col"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "c_" + s
	}
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

// writeCSV writes the table as CSV with a header.
func (t *pgTable) writeCSV(file string) error {
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	if err := w.Write(t.columns); err != nil {
		f.Close()
		return err
	}
	for _, row := range t.rows {
		if len(row) < len(t.columns) {
			row = append(row, make([]string, len(t.columns)-len(row))...)
		}
		if err := w.Write(row); err != nil {
			f.Close()
			return err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// sql returns the statements creating and loading the table.
func (t *pgTable) sql() string {
	types := t.columnTypes()
	var b strings.Builder
	fmt.Fprintf(&b, "DROP TABLE IF EXISTS %q;\nCREATE TABLE %q (\n", t.name, t.name)
	used := map[string]int{}
	for i, c := range t.columns {
		id := pgIdent(c)
		if n := used[id]; n > 0 {
			id = fmt.Sprintf("%s_%d", id, n)
		}
		used[pgIdent(c)]++
		sep := ","
		if i == len(t.columns)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "  %q %s%s\n", id, types[i], sep)
	}
	fmt.Fprintf(&b, ");\nCOPY %q FROM '/csv/%s.csv' WITH (FORMAT csv, HEADER true);\n\n", t.name, t.name)
	return b.String()
}

// summarySource is a directory with Mattermost summary files.
type summarySource struct {
	// name is "export" or the run directory name.
	name string
	// label is the run label ("" for the export).
	label string
	dir   string
}

// writePostgres renders the Postgres init script and data files from the
// Mattermost summaries (the export's and the per-run ones) and the
// Performance Insights SQL statements.
func (v *viewer) writePostgres() error {
	initDir, err := v.mkdir("postgres", "init")
	if err != nil {
		return err
	}
	csvDir, err := v.mkdir("postgres", "csv")
	if err != nil {
		return err
	}

	var sources []summarySource
	if v.has("mattermost") {
		sources = append(sources, summarySource{name: "export", dir: filepath.Join(v.root, "mattermost")})
	}
	runsDir := filepath.Join(filepath.Dir(v.root), RunsDir)
	for _, run := range v.manifest.Runs {
		dir := filepath.Join(runsDir, RunDirName(run), "mattermost")
		if _, err := os.Stat(dir); err == nil {
			sources = append(sources, summarySource{name: RunDirName(run), label: run.Label, dir: dir})
		}
	}

	tables := map[string]*pgTable{}
	table := func(name string, fixed ...string) *pgTable {
		if t, ok := tables[name]; ok {
			return t
		}
		t := newPGTable(name, fixed...)
		tables[name] = t
		return t
	}

	sourcesT := table("mm_sources", "source", "label", "mattermost_version", "generated_at", "instance", "exact_counts")
	summaryT := table("mm_summary", "source", "label", "section", "key", "value")
	for _, src := range sources {
		err := filepath.Walk(src.dir, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(src.dir, p)
			rel = filepath.ToSlash(rel)
			switch {
			case rel == "summary.json":
				return loadSummaryJSON(p, src, sourcesT, summaryT)
			case strings.HasSuffix(rel, ".csv"):
				extra := map[string]string{"source": src.name, "label": src.label}
				name := strings.TrimSuffix(rel, ".csv")
				if strings.HasPrefix(name, "health/") {
					// health/<instance>/<query>
					parts := strings.SplitN(name, "/", 3)
					if len(parts) != 3 {
						return nil
					}
					extra["db_instance"] = parts[1]
					name = "health/" + parts[2]
				}
				t := table("mm_"+pgIdent(name), "source", "label")
				f, err := os.Open(p)
				if err != nil {
					return err
				}
				defer f.Close()
				if err := t.addCSV(f, extra); err != nil {
					return fmt.Errorf("%s: %w", p, err)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	if err := v.loadPITopSQL(table("pi_top_sql", "instance", "dbi_resource_id", "grp", "id", "total_load", "statement")); err != nil {
		return err
	}

	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	var script strings.Builder
	script.WriteString("-- Generated by ltctl results view.\n\\set ON_ERROR_STOP on\n\n")
	for _, name := range names {
		t := tables[name]
		if err := t.writeCSV(filepath.Join(csvDir, name+".csv")); err != nil {
			return err
		}
		script.WriteString(t.sql())
	}
	return os.WriteFile(filepath.Join(initDir, "01-load.sql"), []byte(script.String()), 0o644)
}

func loadSummaryJSON(file string, src summarySource, sourcesT, summaryT *pgTable) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var s struct {
		GeneratedAt       string         `json:"generated_at"`
		MattermostVersion string         `json:"mattermost_version"`
		Instance          string         `json:"instance"`
		ExactCounts       bool           `json:"exact_counts"`
		Totals            map[string]any `json:"totals"`
		Estimates         map[string]any `json:"estimates"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	sourcesT.addRow(map[string]string{
		"source": src.name, "label": src.label, "mattermost_version": s.MattermostVersion,
		"generated_at": s.GeneratedAt, "instance": s.Instance, "exact_counts": strconv.FormatBool(s.ExactCounts),
	})
	for section, values := range map[string]map[string]any{"totals": s.Totals, "estimates": s.Estimates} {
		for k, val := range values {
			if val == nil {
				continue
			}
			summaryT.addRow(map[string]string{"source": src.name, "label": src.label, "section": section, "key": k, "value": fmt.Sprint(val)})
		}
	}
	return nil
}

// loadPITopSQL loads the Performance Insights top statements with their full
// text.
func (v *viewer) loadPITopSQL(t *pgTable) error {
	names := map[string]string{}
	for _, inst := range v.manifest.Resources.DBInstances {
		names[inst.DBIResourceID] = inst.Identifier
	}
	dirs, _ := filepath.Glob(filepath.Join(v.root, "aws", "pi", "*"))
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, "top_sql.json"))
		if err != nil {
			continue
		}
		var top []piTopKey
		if err := json.Unmarshal(data, &top); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
		dbi := filepath.Base(dir)
		for _, k := range top {
			id := k.Dimensions[k.Group+".id"]
			stmt := k.Dimensions[k.Group+".statement"]
			if full, err := os.ReadFile(filepath.Join(dir, "sql_text", safeName(id)+".sql")); err == nil && id != "" {
				stmt = string(full)
			}
			t.addRow(map[string]string{
				"instance": names[dbi], "dbi_resource_id": dbi, "grp": k.Group, "id": id,
				"total_load": strconv.FormatFloat(k.Total, 'f', -1, 64), "statement": stmt,
			})
		}
	}
	return nil
}
