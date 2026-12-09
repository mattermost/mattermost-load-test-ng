// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// cloudWatchStats are the statistics fetched for every metric.
var cloudWatchStats = []string{"Average", "Minimum", "Maximum", "Sum"}

// cwTarget is a resource whose CloudWatch metrics are exported.
type cwTarget struct {
	namespace string
	// dims select the metrics; ListMetrics returns every metric that has these
	// dimensions (possibly with extra ones).
	dims   []cwtypes.DimensionFilter
	id     string
	labels map[string]string
}

func cloudWatchTargets(res Resources) []cwTarget {
	var targets []cwTarget
	dim := func(name, value string) []cwtypes.DimensionFilter {
		return []cwtypes.DimensionFilter{{Name: aws.String(name), Value: aws.String(value)}}
	}
	for _, inst := range res.DBInstances {
		targets = append(targets, cwTarget{
			namespace: "AWS/RDS", dims: dim("DBInstanceIdentifier", inst.Identifier), id: inst.Identifier,
			labels: map[string]string{"resource_id": inst.Identifier, "name": inst.Identifier, "role": "db"},
		})
	}
	if res.DBCluster != "" {
		targets = append(targets, cwTarget{
			namespace: "AWS/RDS", dims: dim("DBClusterIdentifier", res.DBCluster), id: res.DBCluster,
			labels: map[string]string{"resource_id": res.DBCluster, "name": res.DBCluster, "role": "db-cluster"},
		})
	}
	for _, inst := range res.EC2Instances {
		targets = append(targets, cwTarget{
			namespace: "AWS/EC2", dims: dim("InstanceId", inst.ID), id: inst.ID,
			labels: map[string]string{"resource_id": inst.ID, "name": inst.Name, "role": inst.Role},
		})
		for _, vol := range inst.VolumeIDs {
			targets = append(targets, cwTarget{
				namespace: "AWS/EBS", dims: dim("VolumeId", vol), id: vol,
				labels: map[string]string{"resource_id": vol, "name": inst.Name, "role": inst.Role, "instance_id": inst.ID},
			})
		}
	}
	if res.RedisCluster != "" {
		targets = append(targets, cwTarget{
			namespace: "AWS/ElastiCache", dims: dim("CacheClusterId", res.RedisCluster), id: res.RedisCluster,
			labels: map[string]string{"resource_id": res.RedisCluster, "name": res.RedisCluster, "role": "redis"},
		})
	}
	if res.ESDomain != "" {
		dims := dim("DomainName", res.ESDomain)
		if res.AccountID != "" {
			dims = append(dims, cwtypes.DimensionFilter{Name: aws.String("ClientId"), Value: aws.String(res.AccountID)})
		}
		targets = append(targets, cwTarget{
			namespace: "AWS/ES", dims: dims, id: res.ESDomain,
			labels: map[string]string{"resource_id": res.ESDomain, "name": res.ESDomain, "role": "opensearch"},
		})
	}
	return targets
}

// cloudWatchPeriod returns the finest period CloudWatch can return for data
// starting at start: 1-minute data is kept 15 days, 5-minute data 63 days.
func cloudWatchPeriod(start, now time.Time) int32 {
	age := now.Sub(start)
	switch {
	case age <= 15*24*time.Hour:
		return 60
	case age <= 63*24*time.Hour:
		return 300
	default:
		return 3600
	}
}

// cwSeries is the raw output for a single metric + statistic.
type cwSeries struct {
	Metric     string            `json:"metric"`
	Dimensions map[string]string `json:"dimensions"`
	Stat       string            `json:"stat"`
	Period     int32             `json:"period"`
	Timestamps []time.Time       `json:"timestamps"`
	Values     []float64         `json:"values"`
}

func exportCloudWatch(ctx context.Context, env *Env, out Output) error {
	client := cloudwatch.NewFromConfig(env.AWS)
	targets := cloudWatchTargets(env.Resources)
	if len(targets) == 0 {
		return errors.New("no AWS resources found to export CloudWatch metrics for")
	}

	now := time.Now().UTC()
	period := cloudWatchPeriod(env.Lifetime.Start, now)
	if period > 60 {
		env.Warn("the deployment is older than 15 days: CloudWatch metrics are exported at %ds resolution", period)
	}

	set := newMetricSet()
	var failed []string
	for _, target := range targets {
		data, err := exportCloudWatchTarget(ctx, client, target, env.Lifetime, period, set)
		if err != nil {
			mlog.Warn("failed to export CloudWatch metrics", mlog.String("namespace", target.namespace), mlog.String("id", target.id), mlog.Err(err))
			failed = append(failed, fmt.Sprintf("%s/%s: %s", target.namespace, target.id, err))
			continue
		}
		if len(data) == 0 {
			continue
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		name := fmt.Sprintf("aws/cloudwatch/%s/%s.json.zst", safeName(strings.ReplaceAll(target.namespace, "/", "_")), safeName(target.id))
		if err := putZstd(ctx, out, name, func(w io.Writer) error { _, err := w.Write(raw); return err }); err != nil {
			return err
		}
	}

	if err := putMetricSet(ctx, out, CompAWSCloudWatch, set); err != nil {
		return err
	}

	if len(failed) > 0 {
		err := fmt.Errorf("failed for %d of %d resources: %s", len(failed), len(targets), strings.Join(failed, "; "))
		if len(failed) == len(targets) {
			return err
		}
		return partialError{err}
	}
	return nil
}

func exportCloudWatchTarget(ctx context.Context, client *cloudwatch.Client, target cwTarget, window Window, period int32, set *metricSet) ([]*cwSeries, error) {
	var metrics []cwtypes.Metric
	listPaginator := cloudwatch.NewListMetricsPaginator(client, &cloudwatch.ListMetricsInput{
		Namespace:  aws.String(target.namespace),
		Dimensions: target.dims,
	})
	for listPaginator.HasMorePages() {
		page, err := listPaginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("ListMetrics: %w", err)
		}
		metrics = append(metrics, page.Metrics...)
	}
	if len(metrics) == 0 {
		return nil, nil
	}

	type queryRef struct {
		metric cwtypes.Metric
		stat   string
	}
	var queries []cwtypes.MetricDataQuery
	refs := map[string]queryRef{}
	for i, m := range metrics {
		for j, stat := range cloudWatchStats {
			id := fmt.Sprintf("q%d_%d", i, j)
			metric := m
			queries = append(queries, cwtypes.MetricDataQuery{
				Id: aws.String(id),
				MetricStat: &cwtypes.MetricStat{
					Metric: &metric,
					Period: aws.Int32(period),
					Stat:   aws.String(stat),
				},
				ReturnData: aws.Bool(true),
			})
			refs[id] = queryRef{metric: m, stat: stat}
		}
	}

	byID := map[string]*cwSeries{}
	for start := 0; start < len(queries); start += 500 {
		end := min(start+500, len(queries))
		paginator := cloudwatch.NewGetMetricDataPaginator(client, &cloudwatch.GetMetricDataInput{
			StartTime:         aws.Time(window.Start),
			EndTime:           aws.Time(window.End),
			MetricDataQueries: queries[start:end],
			ScanBy:            cwtypes.ScanByTimestampAscending,
		})
		for paginator.HasMorePages() {
			page, err := paginator.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("GetMetricData: %w", err)
			}
			for _, res := range page.MetricDataResults {
				id := aws.ToString(res.Id)
				ref, ok := refs[id]
				if !ok {
					continue
				}
				s := byID[id]
				if s == nil {
					dims := map[string]string{}
					for _, d := range ref.metric.Dimensions {
						dims[aws.ToString(d.Name)] = aws.ToString(d.Value)
					}
					s = &cwSeries{Metric: aws.ToString(ref.metric.MetricName), Dimensions: dims, Stat: ref.stat, Period: period}
					byID[id] = s
				}
				s.Timestamps = append(s.Timestamps, res.Timestamps...)
				s.Values = append(s.Values, res.Values...)
			}
		}
	}

	nsPart := strings.ToLower(strings.TrimPrefix(target.namespace, "AWS/"))
	var data []*cwSeries
	for _, s := range byID {
		if len(s.Values) == 0 {
			continue
		}
		data = append(data, s)
		labels := map[string]string{}
		for k, v := range target.labels {
			labels[k] = v
		}
		for k, v := range s.Dimensions {
			labels["dim_"+k] = v
		}
		name := metricName("cloudwatch", nsPart, s.Metric, s.Stat)
		for i, ts := range s.Timestamps {
			if i < len(s.Values) {
				set.add(name, labels, ts, s.Values[i])
			}
		}
	}
	return data, nil
}
