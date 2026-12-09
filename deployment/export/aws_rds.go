// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// filterLogEvents streams every event of a log group (optionally limited to
// some streams) in the window to fn.
func filterLogEvents(ctx context.Context, client *cloudwatchlogs.Client, group string, streams []string, window Window, fn func(cwltypes.FilteredLogEvent) error) error {
	paginator := cloudwatchlogs.NewFilterLogEventsPaginator(client, &cloudwatchlogs.FilterLogEventsInput{
		LogGroupName:   aws.String(group),
		LogStreamNames: streams,
		StartTime:      aws.Int64(window.Start.UnixMilli()),
		EndTime:        aws.Int64(window.End.UnixMilli()),
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, ev := range page.Events {
			if err := fn(ev); err != nil {
				return err
			}
		}
	}
	return nil
}

func isResourceNotFound(err error) bool {
	var nf *cwltypes.ResourceNotFoundException
	return errors.As(err, &nf)
}

// enhancedMonitoringOn reports whether Enhanced Monitoring is known to be
// enabled on a DB instance. The deployer config cannot tell: the deployment
// creates the instances without it when it uses an existing cluster or cannot
// get the monitoring role.
func enhancedMonitoringOn(inst DBInstance) bool {
	return inst.MonitoringInterval != nil && *inst.MonitoringInterval > 0
}

// emStreamExists reports whether RDS ever wrote Enhanced Monitoring data for
// a DB instance (its stream in the RDSOSMetrics log group).
func emStreamExists(ctx context.Context, client *cloudwatchlogs.Client, dbiResourceID string) (bool, error) {
	out, err := client.DescribeLogStreams(ctx, &cloudwatchlogs.DescribeLogStreamsInput{
		LogGroupName:        aws.String("RDSOSMetrics"),
		LogStreamNamePrefix: aws.String(dbiResourceID),
	})
	if isResourceNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, s := range out.LogStreams {
		if aws.ToString(s.LogStreamName) == dbiResourceID {
			return true, nil
		}
	}
	return false, nil
}

// exportEnhancedMonitoring exports the RDS Enhanced Monitoring OS metrics,
// stored by RDS in the RDSOSMetrics log group (one stream per DbiResourceId).
// Instances with Enhanced Monitoring disabled and no data are skipped and
// logged; when that holds for all of them the component is skipped rather
// than failed.
func exportEnhancedMonitoring(ctx context.Context, env *Env, out Output) error {
	client := cloudwatchlogs.NewFromConfig(env.AWS)
	set := newMetricSet()
	var errs []error
	var disabled []string
	exported := 0

	for _, inst := range env.Resources.DBInstances {
		if inst.DBIResourceID == "" {
			errs = append(errs, fmt.Errorf("%s: unknown DbiResourceId", inst.Identifier))
			continue
		}
		// Off, or unknown when the instance lookup failed.
		off := !enhancedMonitoringOn(inst)
		if off {
			// Data may still exist from when it was enabled: only skip the
			// instance when RDS never wrote any.
			exists, err := emStreamExists(ctx, client, inst.DBIResourceID)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", inst.Identifier, err))
				continue
			}
			if !exists {
				mlog.Info("Enhanced Monitoring is disabled or never ran on the DB instance, skipping its OS metrics", mlog.String("instance", inst.Identifier))
				disabled = append(disabled, inst.Identifier)
				continue
			}
		}
		labels := map[string]string{"instance": inst.Identifier, "dbi_resource_id": inst.DBIResourceID}
		events := 0
		err := putZstd(ctx, out, "aws/enhanced-monitoring/"+safeName(inst.DBIResourceID)+".jsonl.zst", func(w io.Writer) error {
			bw := bufio.NewWriter(w)
			err := filterLogEvents(ctx, client, "RDSOSMetrics", []string{inst.DBIResourceID}, env.Lifetime, func(ev cwltypes.FilteredLogEvent) error {
				msg := aws.ToString(ev.Message)
				events++
				addEnhancedMonitoringSample(set, labels, msg)
				_, err := bw.WriteString(msg + "\n")
				return err
			})
			if err != nil {
				return err
			}
			return bw.Flush()
		})
		switch {
		case err != nil && isResourceNotFound(err):
			errs = append(errs, fmt.Errorf("%s: no Enhanced Monitoring data although it is enabled on the instance", inst.Identifier))
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", inst.Identifier, err))
		case events == 0 && off:
			mlog.Info("Enhanced Monitoring is disabled on the DB instance and has no data in the window", mlog.String("instance", inst.Identifier))
			disabled = append(disabled, inst.Identifier)
		case events == 0:
			errs = append(errs, fmt.Errorf("%s: no Enhanced Monitoring events in the window", inst.Identifier))
		default:
			exported++
		}
	}

	if err := putMetricSet(ctx, out, CompAWSEnhancedMonitor, set); err != nil {
		return err
	}
	if len(errs) > 0 {
		if exported == 0 {
			return errors.Join(errs...)
		}
		return partialError{errors.Join(errs...)}
	}
	if exported == 0 && len(disabled) > 0 {
		return skippedError{fmt.Sprintf("Enhanced Monitoring is disabled or never ran on the DB instances (%s): set TerraformDBSettings.EnhancedMonitoringInterval > 0 to collect OS metrics", strings.Join(disabled, ", "))}
	}
	return nil
}

// emLabelKeys are the fields used to label entries of array groups.
var emLabelKeys = []string{"interface", "device", "mountPoint", "name"}

// addEnhancedMonitoringSample flattens an Enhanced Monitoring JSON document
// into rds_os_<group>_<field> gauges. The per-process list is skipped.
func addEnhancedMonitoringSample(set *metricSet, base map[string]string, msg string) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(msg), &doc); err != nil {
		return
	}
	tsStr, _ := doc["timestamp"].(string)
	ts, err := time.Parse(time.RFC3339, tsStr)
	if err != nil {
		return
	}
	for group, v := range doc {
		if group == "processList" {
			continue
		}
		switch val := v.(type) {
		case float64:
			set.add(metricName("rds_os", group), base, ts, val)
		case map[string]any:
			for field, fv := range val {
				if f, ok := fv.(float64); ok {
					set.add(metricName("rds_os", group, field), base, ts, f)
				}
			}
		case []any:
			for _, item := range val {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				labels := map[string]string{}
				for k, v := range base {
					labels[k] = v
				}
				for _, lk := range emLabelKeys {
					if s, ok := obj[lk].(string); ok {
						labels[lk] = s
					}
				}
				for field, fv := range obj {
					if f, ok := fv.(float64); ok {
						set.add(metricName("rds_os", group, field), labels, ts, f)
					}
				}
			}
		}
	}
}

// exportRDSLogs exports the PostgreSQL logs: from CloudWatch Logs when the
// cluster publishes them there (they outlive the cluster), otherwise from the
// instances' log files (which disappear with them).
func exportRDSLogs(ctx context.Context, env *Env, out Output) error {
	logsClient := cloudwatchlogs.NewFromConfig(env.AWS)
	group := terraform.PostgresLogGroupName(env.Resources.DBCluster)

	var streams []string
	paginator := cloudwatchlogs.NewDescribeLogStreamsPaginator(logsClient, &cloudwatchlogs.DescribeLogStreamsInput{
		LogGroupName: aws.String(group),
	})
	groupFound := true
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			if isResourceNotFound(err) {
				groupFound = false
				break
			}
			return fmt.Errorf("failed to list log streams of %s: %w", group, err)
		}
		for _, s := range page.LogStreams {
			// Stream names repeat across deployments with the same cluster name:
			// only keep the ones active during this deployment.
			if s.LastEventTimestamp != nil && time.UnixMilli(*s.LastEventTimestamp).Before(env.Lifetime.Start) {
				continue
			}
			streams = append(streams, aws.ToString(s.LogStreamName))
		}
	}

	if groupFound && len(streams) > 0 {
		var errs []error
		for _, stream := range streams {
			err := putZstd(ctx, out, "aws/rds-logs/"+safeName(stream)+".log.zst", func(w io.Writer) error {
				bw := bufio.NewWriter(w)
				err := filterLogEvents(ctx, logsClient, group, []string{stream}, env.Lifetime, func(ev cwltypes.FilteredLogEvent) error {
					_, err := fmt.Fprintf(bw, "%s %s\n", time.UnixMilli(aws.ToInt64(ev.Timestamp)).UTC().Format(time.RFC3339Nano), strings.TrimRight(aws.ToString(ev.Message), "\n"))
					return err
				})
				if err != nil {
					return err
				}
				return bw.Flush()
			})
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", stream, err))
			}
		}
		return errors.Join(errs...)
	}

	mlog.Info("PostgreSQL logs are not in CloudWatch Logs; downloading the instances' log files", mlog.String("log_group", group))
	return exportRDSLogFiles(ctx, env, out)
}

func exportRDSLogFiles(ctx context.Context, env *Env, out Output) error {
	client := rds.NewFromConfig(env.AWS)
	var errs []error
	files := 0
	for _, inst := range env.Resources.DBInstances {
		paginator := rds.NewDescribeDBLogFilesPaginator(client, &rds.DescribeDBLogFilesInput{
			DBInstanceIdentifier: aws.String(inst.Identifier),
			FileLastWritten:      aws.Int64(env.Lifetime.Start.UnixMilli()),
		})
		for paginator.HasMorePages() {
			page, err := paginator.NextPage(ctx)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", inst.Identifier, err))
				break
			}
			for _, f := range page.DescribeDBLogFiles {
				name := aws.ToString(f.LogFileName)
				objName := fmt.Sprintf("aws/rds-logs/%s/%s.zst", safeName(inst.Identifier), safeName(strings.ReplaceAll(name, "/", "_")))
				err := putZstd(ctx, out, objName, func(w io.Writer) error {
					marker := aws.String("0")
					for {
						portion, err := client.DownloadDBLogFilePortion(ctx, &rds.DownloadDBLogFilePortionInput{
							DBInstanceIdentifier: aws.String(inst.Identifier),
							LogFileName:          aws.String(name),
							Marker:               marker,
						})
						if err != nil {
							return err
						}
						if _, err := io.WriteString(w, aws.ToString(portion.LogFileData)); err != nil {
							return err
						}
						if !aws.ToBool(portion.AdditionalDataPending) {
							return nil
						}
						marker = portion.Marker
					}
				})
				if err != nil {
					errs = append(errs, fmt.Errorf("%s/%s: %w", inst.Identifier, name, err))
					continue
				}
				files++
			}
		}
	}
	if files == 0 && len(errs) == 0 {
		return errors.New("no PostgreSQL log files found")
	}
	if len(errs) > 0 && files > 0 {
		return partialError{errors.Join(errs...)}
	}
	return errors.Join(errs...)
}

// exportAWSMetadata exports descriptions of the deployment's resources, RDS
// events and parameter values.
func exportAWSMetadata(ctx context.Context, env *Env, out Output) error {
	rdsClient := rds.NewFromConfig(env.AWS)
	ec2Client := ec2.NewFromConfig(env.AWS)
	var errs []error

	put := func(name string, v any) {
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			errs = append(errs, err)
			return
		}
		if err := putBytes(ctx, out, name, data); err != nil {
			errs = append(errs, err)
		}
	}

	resJSON := env.Resources
	put("aws/resources.json", resJSON)

	var instanceIDs []string
	var volumeIDs []string
	for _, inst := range env.Resources.EC2Instances {
		instanceIDs = append(instanceIDs, inst.ID)
		volumeIDs = append(volumeIDs, inst.VolumeIDs...)
	}
	if len(instanceIDs) > 0 {
		if resp, err := ec2Client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: instanceIDs}); err == nil {
			put("aws/ec2-instances.json", resp.Reservations)
		} else {
			errs = append(errs, fmt.Errorf("DescribeInstances: %w", err))
		}
	}
	if len(volumeIDs) > 0 {
		if resp, err := ec2Client.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{VolumeIds: volumeIDs}); err == nil {
			put("aws/ec2-volumes.json", resp.Volumes)
		} else {
			errs = append(errs, fmt.Errorf("DescribeVolumes: %w", err))
		}
	}

	if env.Resources.DBCluster != "" {
		clusters, err := rdsClient.DescribeDBClusters(ctx, &rds.DescribeDBClustersInput{DBClusterIdentifier: aws.String(env.Resources.DBCluster)})
		if err != nil {
			errs = append(errs, fmt.Errorf("DescribeDBClusters: %w", err))
		} else {
			put("aws/rds-clusters.json", clusters.DBClusters)
			for _, c := range clusters.DBClusters {
				if pg := aws.ToString(c.DBClusterParameterGroup); pg != "" {
					var params []rdstypes.Parameter
					p := rds.NewDescribeDBClusterParametersPaginator(rdsClient, &rds.DescribeDBClusterParametersInput{DBClusterParameterGroupName: aws.String(pg)})
					for p.HasMorePages() {
						page, err := p.NextPage(ctx)
						if err != nil {
							errs = append(errs, fmt.Errorf("DescribeDBClusterParameters: %w", err))
							break
						}
						params = append(params, page.Parameters...)
					}
					put("aws/rds-cluster-parameters.json", params)
				}
			}
		}

		instances, err := rdsClient.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
			Filters: []rdstypes.Filter{{Name: aws.String("db-cluster-id"), Values: []string{env.Resources.DBCluster}}},
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("DescribeDBInstances: %w", err))
		} else {
			put("aws/rds-instances.json", instances.DBInstances)
			groups := map[string]bool{}
			for _, inst := range instances.DBInstances {
				for _, pg := range inst.DBParameterGroups {
					groups[aws.ToString(pg.DBParameterGroupName)] = true
				}
			}
			names := make([]string, 0, len(groups))
			for g := range groups {
				names = append(names, g)
			}
			sort.Strings(names)
			for _, g := range names {
				var params []rdstypes.Parameter
				p := rds.NewDescribeDBParametersPaginator(rdsClient, &rds.DescribeDBParametersInput{DBParameterGroupName: aws.String(g)})
				for p.HasMorePages() {
					page, err := p.NextPage(ctx)
					if err != nil {
						errs = append(errs, fmt.Errorf("DescribeDBParameters(%s): %w", g, err))
						break
					}
					params = append(params, page.Parameters...)
				}
				put("aws/rds-parameters-"+safeName(g)+".json", params)
			}
		}

		// RDS keeps events for 14 days.
		start := env.Lifetime.Start
		if oldest := time.Now().Add(-14*24*time.Hour + time.Minute); start.Before(oldest) {
			start = oldest
		}
		var events []rdstypes.Event
		for _, src := range []struct {
			typ rdstypes.SourceType
			id  string
		}{{rdstypes.SourceTypeDbCluster, env.Resources.DBCluster}} {
			p := rds.NewDescribeEventsPaginator(rdsClient, &rds.DescribeEventsInput{
				SourceType: src.typ, SourceIdentifier: aws.String(src.id),
				StartTime: aws.Time(start), EndTime: aws.Time(env.Lifetime.End),
			})
			for p.HasMorePages() {
				page, err := p.NextPage(ctx)
				if err != nil {
					errs = append(errs, fmt.Errorf("DescribeEvents: %w", err))
					break
				}
				events = append(events, page.Events...)
			}
		}
		for _, inst := range env.Resources.DBInstances {
			p := rds.NewDescribeEventsPaginator(rdsClient, &rds.DescribeEventsInput{
				SourceType: rdstypes.SourceTypeDbInstance, SourceIdentifier: aws.String(inst.Identifier),
				StartTime: aws.Time(start), EndTime: aws.Time(env.Lifetime.End),
			})
			for p.HasMorePages() {
				page, err := p.NextPage(ctx)
				if err != nil {
					errs = append(errs, fmt.Errorf("DescribeEvents(%s): %w", inst.Identifier, err))
					break
				}
				events = append(events, page.Events...)
			}
		}
		put("aws/rds-events.json", events)
	}

	if len(errs) > 0 {
		return partialError{errors.Join(errs...)}
	}
	return nil
}
