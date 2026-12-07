# Exporting load-test results

A Terraform deployment keeps its metrics, logs and profiles on the metrics
instance, and the AWS-side metrics with the resources. Keeping the deployment up
just to look at them costs money. `ltctl results export` copies everything
needed to analyse a load test into a local directory and/or an S3 bucket, and
`ltctl results view` brings up a local Grafana with the same dashboards over the
exported data, long after the deployment is destroyed.

## What is exported

| Component | Content | Notes |
|---|---|---|
| `prometheus` | The whole Prometheus TSDB of the metrics instance | Full resolution, every series |
| `loki` | The whole Loki store (server, agent and proxy logs) | |
| `pyroscope` | The whole Pyroscope store (CPU, memory, goroutine, block, mutex profiles) | |
| `grafana` | Every dashboard (full JSON), the datasources, the annotations | |
| `collect` | What `ltctl collect` gathers: logs, configs and system info of every instance | Mattermost config with secrets removed |
| `aws-cloudwatch` | Every CloudWatch metric of the RDS instances and cluster, EC2 instances, EBS volumes, ElastiCache and OpenSearch, with Average/Minimum/Maximum/Sum | Highest resolution CloudWatch still has |
| `aws-pi` | Performance Insights: DB load by wait event, SQL, user, host, application...; every OS and DB counter metric at 1 minute; DB load at 1 second during the load-test runs; the top SQL with their full text | |
| `aws-enhanced-monitoring` | RDS Enhanced Monitoring OS metrics (per process too) | Raw JSON and as metrics. Skipped, with a log line, for DB instances where Enhanced Monitoring is disabled |
| `aws-rds-logs` | PostgreSQL logs | From CloudWatch Logs, or from the instances when not published there |
| `aws-metadata` | Instance types, volumes, DB cluster and instance settings, DB parameter groups, RDS events | |
| `mattermost` | A summary of the Mattermost database (below) and DB health data of every DB instance | PostgreSQL only |

The CloudWatch, Performance Insights and Enhanced Monitoring metrics are also
converted to Prometheus metrics (`cloudwatch_*`, `pi_*`, `rds_os_*`) so the
viewer can graph them next to the load-test metrics.

A component whose feature is disabled for the deployment (no metrics instance,
Performance Insights or Enhanced Monitoring turned off, ...) is skipped instead
of failing the export: the reason is logged and recorded in the manifest, and
the rest is exported as usual. For example, with `EnhancedMonitoringInterval`
set to 0 (or when its IAM role could not be set up), the export logs
`component skipped component=aws-enhanced-monitoring reason="Enhanced Monitoring
is disabled on the DB instances (...)"` and the viewer leaves out the Enhanced
Monitoring panels. Data recorded while it was still enabled is exported.

### Mattermost summary

By default only a summary of the Mattermost data is exported, not the data
itself: counts of users (active, deleted, bots, guests), teams, channels by type,
posts (root and replies), threads, reactions, files and posts with files, custom
emoji, user groups, drafts, scheduled posts and bookmarks; posts and members per
channel, members per team; histograms of channels per user, teams per user,
channel sizes, replies and participants per thread; posts per user and per day;
the ABAC policies, the channels they apply to and their member counts, the
custom profile attribute fields and value distributions; roles, schemes and
their team and channel assignments. Every query result is a CSV file with names,
not only ids. `summary.json` holds the scalar totals.

The data queries run on a reader instance (the writer if there is none), in a
read-only session with a 10 minute statement timeout. The row counts of the
largest tables (posts, reactions, channel members...) are estimated from the
table statistics, and posts per user, per type and per day from a 1% sample;
pass `--exact-counts` to count them exactly (slower, and it reads those tables
in full).

The DB health data (table and index sizes and statistics, `pg_stat_statements`,
settings) is collected from every instance, writer and readers.

A full copy of the database is not part of the export. If you need one, take a
cluster snapshot (`aws rds create-db-cluster-snapshot`) or a `pg_dump` (see
[database access](terraform_loadtest.md#database-access)) before destroying
the deployment.

## Exporting

An SSH agent with the deployment's key is needed, as for `ltctl collect`.

```sh
ltctl results export --output-dir ./exports
ltctl results export --s3-bucket my-results-bucket
ltctl results export --output-dir ./exports --s3-bucket my-results-bucket
```

The destinations default to `ExportSettings` in the deployer config. With both,
the export is written locally first and then uploaded. The S3 bucket must exist,
and it cannot be the deployment's own bucket (emptied on destroy) or
Mattermost's file store bucket.

The export lands in `<output-dir>/<cluster>/<export-id>/` and
`s3://<bucket>/<prefix>/<cluster>/<export-id>/`, where the export id is the UTC
start time (`20261207T101500Z`). `manifest.json` is written last: an export
without it is incomplete.

While Prometheus, Loki and Pyroscope are archived, the export stops them for a
few minutes, so their data is consistent on disk, and restarts them afterwards. A guard unit on the metrics instance restarts them even if
`ltctl` dies or loses its connection.

Other options:

- `--skip <component,...>` skips components (or the groups `metrics-node` and
  `aws`).
- `--resume <export root>` completes an incomplete export (failed components,
  failed uploads) in place.
- `--deployment-id deployment0 --comparison-config comparison.json` exports one
  of the deployments of a comparison.

The command fails if any component failed; the manifest records what succeeded,
with a status and error per component and a SHA-256 per file.

### Exporting on destroy

When `ExportSettings.OutputDir` or `ExportSettings.S3Bucket` is set,
`ltctl deployment destroy` (with or without `--do-not-destroy-metrics-instance`)
and `ltctl comparison destroy` export the results first if a load test ran since
the last export. `ExportSettings.ExportOnDestroy` controls what happens when
the export fails:

- `best-effort` (default): log the failure and destroy anyway.
- `required`: abort the destroy if a critical part failed (the metrics node
  archives, Performance Insights, the Mattermost summary, and the RDS logs when
  they are not in CloudWatch Logs).
- `off`: never export on destroy.

`--skip-export` bypasses the export. With no destination configured, destroy
warns about what will be lost.

### Comparisons

`ltctl comparison run` keeps a Mattermost summary of every load test, right after
it ends (the database is reset between the base and new runs), in
`<destination>/<cluster>/runs/<run start>-<label>/mattermost/`. The final export
lists them in its manifest, and the viewer loads them all.

## Viewing

Docker with Compose is required.

```sh
ltctl results view ./exports/mycluster/20261207T101500Z
ltctl results view s3://my-results-bucket/loadtest-exports/mycluster/20261207T101500Z
```

The viewer extracts the archives next to the export (in `viewer/`), loads the
AWS metrics into the Prometheus data, and starts Prometheus, Loki, Pyroscope,
PostgreSQL and Grafana with the versions the deployment ran. Grafana is at
<http://127.0.0.1:3000> (`--port` to change it), without login, with:

- every exported dashboard, opening on the last load-test run;
- the exported datasources, with the same names and ids, pointing at the local
  services, so dashboards and Explore work as before;
- an "AWS (exported)" dashboard (RDS, Performance Insights, Enhanced Monitoring,
  EC2, EBS, ElastiCache, OpenSearch);
- a "Mattermost summary" dashboard, over a PostgreSQL database with every summary
  CSV as a table (`mm_*`), `mm_summary` with the totals, and `pi_top_sql` with
  the full text of the top SQL.

S3 exports are downloaded to the user cache directory first. Stop the viewer
with `ltctl results view --down <export>`. Running it again reuses the extracted
data. If the export changed since (for example after `ltctl results export
--resume`), the viewer stops, rebuilds only the data that changed, and starts
again.

## Before you rely on it

- **Performance Insights** keeps data for 7 days on the free tier. Export within
  a week of the load test. The window is capped at 7 days with a warning.
- **CloudWatch** keeps 1-minute data for 15 days, 5-minute data for 63 days, and
  hourly data for 15 months. The export uses the best resolution still
  available. CloudWatch metrics outlive the resources, so the AWS components can
  still be exported after a destroy, as long as the export can find the resources
  (it reads them from the terraform state, so in practice export before destroy).
- **Deployments created before this feature** have no recorded load-test runs,
  no Enhanced Monitoring, no PostgreSQL logs in CloudWatch and 5-minute EC2
  metrics. Run `ltctl deployment create` again to apply the new settings. Loki
  used to keep its data under `/tmp/loki`, which a reboot of the metrics
  instance empties: the next `ltctl deployment create` moves it to
  `/var/lib/loki` (restarting Loki once) before switching the configuration.
- **Enhanced Monitoring and PostgreSQL logs need IAM and CloudWatch Logs
  permissions at create time** (listed below). Without them, `ltctl deployment
  create` logs a warning and creates the deployment without that feature, rather
  than failing.
- The Pyroscope disk retention settings are left at their defaults on the
  metrics instance: when its disk fills up, Pyroscope deletes old profiles.
  Size `StorageSizes.Metrics` for the test.

## AWS permissions

On top of what creating a deployment needs, exporting uses:

- `cloudwatch:ListMetrics`, `cloudwatch:GetMetricData`
- `pi:ListAvailableResourceMetrics`, `pi:GetResourceMetrics`,
  `pi:DescribeDimensionKeys`, `pi:GetDimensionKeyDetails`
- `logs:FilterLogEvents`, `logs:DescribeLogStreams`
- `rds:DescribeDBInstances`, `rds:DescribeDBClusters`,
  `rds:DescribeDBClusterParameters`, `rds:DescribeDBParameters`,
  `rds:DescribeEvents`, `rds:DescribeDBLogFiles`,
  `rds:DownloadDBLogFilePortion`
- `ec2:DescribeInstances`, `ec2:DescribeVolumes`
- `sts:GetCallerIdentity`
- `s3:PutObject`, `s3:GetObject`, `s3:ListBucket`,
  `s3:AbortMultipartUpload` on the export bucket
Creating a deployment also uses, for the features the export relies on:

- `logs:CreateLogGroup`, `logs:PutRetentionPolicy` for the PostgreSQL logs
  group (`ExportPostgresLogsToCloudWatch`)
- `iam:GetRole`, `iam:CreateRole`, `iam:ListAttachedRolePolicies`,
  `iam:AttachRolePolicy` and `iam:PassRole` on the role
  `mattermost-loadtest-rds-monitoring`, for Enhanced Monitoring
  (`EnhancedMonitoringInterval`). The role is created once per AWS account,
  shared by every deployment, and not deleted on destroy, so deployments in
  other regions or by other users don't conflict over it. When it already
  exists, only `iam:GetRole`, `iam:ListAttachedRolePolicies` and `iam:PassRole`
  are needed.

Viewing an S3 export needs `s3:GetObject` and `s3:ListBucket`, with the default
AWS credentials.
