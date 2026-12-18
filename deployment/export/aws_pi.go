// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/pi"
	pitypes "github.com/aws/aws-sdk-go-v2/service/pi/types"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// piMaxQueriesPerRequest is the GetResourceMetrics limit on MetricQueries.
	piMaxQueriesPerRequest = 15
	// piGroupLimit is the maximum number of keys returned per dimension group.
	piGroupLimit = 25
	// piRetention is the default (free tier) Performance Insights retention.
	piRetention = 7 * 24 * time.Hour
	// piHighResChunk bounds the time range of each 1-second query.
	piHighResChunk = time.Hour
)

// piLoadGroups are the dimension groups db.load is broken down by.
var piLoadGroups = []string{"db.wait_event", "db.wait_event_type", "db.sql_tokenized", "db.user", "db.host", "db.application"}

// piSeries is the raw output of one Performance Insights series.
type piSeries struct {
	Metric     string            `json:"metric"`
	Dimensions map[string]string `json:"dimensions,omitempty"`
	Period     int32             `json:"period"`
	Timestamps []time.Time       `json:"timestamps"`
	Values     []float64         `json:"values"`
}

func exportPerformanceInsights(ctx context.Context, env *Env, out Output) error {
	client := pi.NewFromConfig(env.AWS)
	now := time.Now().UTC()

	window := env.Lifetime
	// Keep one hour of margin from the retention edge, where requests fail.
	if oldest := now.Add(-piRetention + time.Hour); window.Start.Before(oldest) {
		env.Warn("Performance Insights only keeps %s of data: data before %s is not exported", piRetention, oldest.Format(time.RFC3339))
		window.Start = oldest
	}

	set := newMetricSet()
	var errs []error
	exported := 0
	for _, inst := range env.Resources.DBInstances {
		if inst.DBIResourceID == "" {
			errs = append(errs, fmt.Errorf("%s: unknown DbiResourceId", inst.Identifier))
			continue
		}
		if err := exportPIInstance(ctx, client, env, inst, window, set, out); err != nil {
			mlog.Warn("failed to export Performance Insights data", mlog.String("instance", inst.Identifier), mlog.Err(err))
			errs = append(errs, fmt.Errorf("%s: %w", inst.Identifier, err))
			continue
		}
		exported++
	}

	if err := putMetricSet(ctx, out, CompAWSPI, set); err != nil {
		return err
	}

	if len(errs) > 0 {
		err := errors.Join(errs...)
		if exported == 0 {
			return err
		}
		return partialError{err}
	}
	return nil
}

func exportPIInstance(ctx context.Context, client *pi.Client, env *Env, inst DBInstance, window Window, set *metricSet, out Output) error {
	id := inst.DBIResourceID
	labels := map[string]string{"instance": inst.Identifier, "dbi_resource_id": id}
	prefix := "aws/pi/" + safeName(id) + "/"

	// Available counter metrics.
	var available []pitypes.ResponseResourceMetric
	listPaginator := pi.NewListAvailableResourceMetricsPaginator(client, &pi.ListAvailableResourceMetricsInput{
		ServiceType: pitypes.ServiceTypeRds,
		Identifier:  aws.String(id),
		MetricTypes: []string{"os", "db"},
	})
	for listPaginator.HasMorePages() {
		page, err := listPaginator.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("ListAvailableResourceMetrics: %w", err)
		}
		available = append(available, page.Metrics...)
	}
	availableJSON, _ := json.MarshalIndent(available, "", "  ")
	if err := putBytes(ctx, out, prefix+"available_metrics.json", availableJSON); err != nil {
		return err
	}

	var raw []*piSeries

	// Counters at 60s over the whole window.
	var counterQueries []pitypes.MetricQuery
	for _, m := range available {
		name := aws.ToString(m.Metric)
		if name == "" || strings.HasPrefix(name, "db.load") || strings.HasPrefix(name, "db.sampledload") {
			continue
		}
		counterQueries = append(counterQueries, pitypes.MetricQuery{Metric: aws.String(name + ".avg")})
	}
	counterQueries = append(counterQueries,
		pitypes.MetricQuery{Metric: aws.String("db.load.avg")},
		pitypes.MetricQuery{Metric: aws.String("db.sampledload.avg")},
	)
	series, err := piQuery(ctx, client, id, counterQueries, window, 60)
	if err != nil {
		return fmt.Errorf("counters: %w", err)
	}
	raw = append(raw, series...)
	addPISeries(set, series, labels, "")

	// db.load by dimension group at 60s over the whole window.
	var groupQueries []pitypes.MetricQuery
	for _, g := range piLoadGroups {
		groupQueries = append(groupQueries, pitypes.MetricQuery{
			Metric:  aws.String("db.load.avg"),
			GroupBy: &pitypes.DimensionGroup{Group: aws.String(g), Limit: aws.Int32(piGroupLimit)},
		})
	}
	series, err = piQuery(ctx, client, id, groupQueries, window, 60)
	if err != nil {
		return fmt.Errorf("db.load groups: %w", err)
	}
	raw = append(raw, series...)
	addPISeries(set, series, labels, "")

	// db.load at 1s inside each recorded load-test run, in chunks.
	highRes := []pitypes.MetricQuery{
		{Metric: aws.String("db.load.avg")},
		{Metric: aws.String("db.load.avg"), GroupBy: &pitypes.DimensionGroup{Group: aws.String("db.wait_event"), Limit: aws.Int32(piGroupLimit)}},
		{Metric: aws.String("db.load.avg"), GroupBy: &pitypes.DimensionGroup{Group: aws.String("db.sql_tokenized"), Limit: aws.Int32(piGroupLimit)}},
	}
	for _, run := range env.Runs {
		runWindow := Window{Start: run.Start, End: run.Stop}
		if runWindow.End.IsZero() {
			runWindow.End = window.End
		}
		if runWindow.Start.Before(window.Start) {
			runWindow.Start = window.Start
		}
		for chunkStart := runWindow.Start; chunkStart.Before(runWindow.End); chunkStart = chunkStart.Add(piHighResChunk) {
			chunkEnd := chunkStart.Add(piHighResChunk)
			if chunkEnd.After(runWindow.End) {
				chunkEnd = runWindow.End
			}
			series, err := piQuery(ctx, client, id, highRes, Window{Start: chunkStart, End: chunkEnd}, 1)
			if err != nil {
				env.Warn("Performance Insights 1s data for %s between %s and %s: %s", inst.Identifier, chunkStart.Format(time.RFC3339), chunkEnd.Format(time.RFC3339), err)
				continue
			}
			addPISeries(set, series, labels, "_1s")
			raw = append(raw, series...)
		}
	}

	rawJSON, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err := putZstd(ctx, out, prefix+"metrics.json.zst", func(w io.Writer) error { _, err := w.Write(rawJSON); return err }); err != nil {
		return err
	}

	return exportPITopSQL(ctx, client, id, window, prefix, out)
}

// piQuery runs queries in batches of piMaxQueriesPerRequest, following NextToken.
func piQuery(ctx context.Context, client *pi.Client, id string, queries []pitypes.MetricQuery, window Window, period int32) ([]*piSeries, error) {
	var all []*piSeries
	for start := 0; start < len(queries); start += piMaxQueriesPerRequest {
		end := min(start+piMaxQueriesPerRequest, len(queries))
		byKey := map[string]*piSeries{}
		var order []string
		var token *string
		for {
			resp, err := client.GetResourceMetrics(ctx, &pi.GetResourceMetricsInput{
				ServiceType:     pitypes.ServiceTypeRds,
				Identifier:      aws.String(id),
				MetricQueries:   queries[start:end],
				StartTime:       aws.Time(window.Start),
				EndTime:         aws.Time(window.End),
				PeriodInSeconds: aws.Int32(period),
				NextToken:       token,
			})
			if err != nil {
				return nil, err
			}
			order = mergePIMetrics(byKey, order, resp.MetricList, period)
			if resp.NextToken == nil || aws.ToString(resp.NextToken) == "" {
				break
			}
			token = resp.NextToken
		}
		for _, k := range order {
			all = append(all, byKey[k])
		}
	}
	return all, nil
}

// mergePIMetrics appends the series of one GetResourceMetrics response to
// byKey, returning the updated key order. Every grouped query also returns the
// ungrouped total (same metric, no dimensions), so a response can hold the
// same series several times: only its first occurrence in a response is kept,
// while later pages (NextToken) extend it.
func mergePIMetrics(byKey map[string]*piSeries, order []string, list []pitypes.MetricKeyDataPoints, period int32) []string {
	seen := map[string]bool{}
	for _, m := range list {
		if m.Key == nil {
			continue
		}
		key := aws.ToString(m.Key.Metric) + "|" + dimsKey(m.Key.Dimensions)
		if seen[key] {
			continue
		}
		seen[key] = true
		s := byKey[key]
		if s == nil {
			s = &piSeries{Metric: aws.ToString(m.Key.Metric), Dimensions: m.Key.Dimensions, Period: period}
			byKey[key] = s
			order = append(order, key)
		}
		for _, dp := range m.DataPoints {
			if dp.Timestamp == nil || dp.Value == nil {
				continue
			}
			s.Timestamps = append(s.Timestamps, *dp.Timestamp)
			s.Values = append(s.Values, *dp.Value)
		}
	}
	return order
}

func dimsKey(d map[string]string) string {
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + d[k] + ";")
	}
	return b.String()
}

// addPISeries adds PI series to the metric set. Statement texts are not used as
// labels (they are long and truncated); the viewer joins them by id.
func addPISeries(set *metricSet, series []*piSeries, base map[string]string, suffix string) {
	for _, s := range series {
		labels := map[string]string{}
		for k, v := range base {
			labels[k] = v
		}
		group := ""
		for k, v := range s.Dimensions {
			if strings.HasSuffix(k, ".statement") {
				continue
			}
			labels[k] = v
			if parts := strings.Split(k, "."); group == "" && len(parts) >= 2 {
				group = parts[0] + "." + parts[1]
			}
		}
		if group != "" {
			labels["group"] = group
		}
		name := metricName("pi", s.Metric) + suffix
		for i, ts := range s.Timestamps {
			set.add(name, labels, ts, s.Values[i])
		}
	}
}

// piTopKey is a top dimension key with its total load.
type piTopKey struct {
	Group      string            `json:"group"`
	Dimensions map[string]string `json:"dimensions"`
	Total      float64           `json:"total"`
}

// exportPITopSQL stores the top SQL digests and statements by load, and the full
// statement text of each.
func exportPITopSQL(ctx context.Context, client *pi.Client, id string, window Window, prefix string, out Output) error {
	var top []piTopKey
	for _, group := range []string{"db.sql_tokenized", "db.sql"} {
		resp, err := client.DescribeDimensionKeys(ctx, &pi.DescribeDimensionKeysInput{
			ServiceType: pitypes.ServiceTypeRds,
			Identifier:  aws.String(id),
			Metric:      aws.String("db.load.avg"),
			StartTime:   aws.Time(window.Start),
			EndTime:     aws.Time(window.End),
			GroupBy:     &pitypes.DimensionGroup{Group: aws.String(group), Limit: aws.Int32(piGroupLimit)},
		})
		if err != nil {
			return fmt.Errorf("DescribeDimensionKeys(%s): %w", group, err)
		}
		for _, k := range resp.Keys {
			top = append(top, piTopKey{Group: group, Dimensions: k.Dimensions, Total: aws.ToFloat64(k.Total)})
		}
	}
	topJSON, _ := json.MarshalIndent(top, "", "  ")
	if err := putBytes(ctx, out, prefix+"top_sql.json", topJSON); err != nil {
		return err
	}

	// Full statement texts (DescribeDimensionKeys truncates them to 500 bytes).
	for _, k := range top {
		var group, idDim, stmtDim string
		switch k.Group {
		case "db.sql":
			group, idDim, stmtDim = "db.sql", "db.sql.id", "db.sql.statement"
		case "db.sql_tokenized":
			group, idDim, stmtDim = "db.sql_tokenized", "db.sql_tokenized.id", "db.sql_tokenized.statement"
		}
		keyID := k.Dimensions[idDim]
		if keyID == "" {
			continue
		}
		text := k.Dimensions[stmtDim]
		resp, err := client.GetDimensionKeyDetails(ctx, &pi.GetDimensionKeyDetailsInput{
			ServiceType:         pitypes.ServiceTypeRds,
			Identifier:          aws.String(id),
			Group:               aws.String(group),
			GroupIdentifier:     aws.String(keyID),
			RequestedDimensions: []string{stmtDim},
		})
		if err == nil {
			for _, d := range resp.Dimensions {
				if aws.ToString(d.Dimension) == stmtDim && aws.ToString(d.Value) != "" {
					text = aws.ToString(d.Value)
				}
			}
		}
		if text == "" {
			continue
		}
		if err := putBytes(ctx, out, prefix+"sql_text/"+safeName(keyID)+".sql", []byte(text)); err != nil {
			return err
		}
	}
	return nil
}
