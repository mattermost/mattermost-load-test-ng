# Exporting load-test results

`ltctl results export` saves a deployment's results locally and/or to S3. `ltctl results view` browses them in a local Grafana after the deployment is destroyed.

## Export

Needs an SSH agent with the deployment key.

```sh
ltctl results export --output-dir ./exports
ltctl results export --s3-bucket my-bucket
```

- Destinations default to `ExportSettings`. The bucket must exist and can't be the deployment's or Mattermost's.
- Output: `<dir>/<cluster>/<UTC start>/`. No `manifest.json` means incomplete.
- Prometheus, Loki and Pyroscope stop for a few minutes while archiving; a guard unit restarts them.
- `--skip <components>` (or groups `metrics-node`, `aws`); `--resume <export dir>`; `--exact-counts`; `--deployment-id` + `--comparison-config` for comparisons.
- Fails if a component fails. Disabled features with no data (e.g. Enhanced Monitoring off) are skipped and logged.

| Component | Content |
|---|---|
| `prometheus`, `loki`, `pyroscope` | Full stores from the metrics instance |
| `grafana` | Dashboards, datasources, annotations |
| `collect` | Same as `ltctl collect` |
| `aws-cloudwatch` | RDS, EC2, EBS, ElastiCache, OpenSearch metrics |
| `aws-pi` | Performance Insights, top SQL, 1s DB load during runs |
| `aws-enhanced-monitoring` | RDS OS metrics |
| `aws-rds-logs` | PostgreSQL logs |
| `aws-metadata` | Instance, volume, DB and parameter settings; RDS events |
| `mattermost` | DB summary as CSVs (PostgreSQL only) |

The `mattermost` component has counts and distributions of users, teams, channels, posts, threads, files, ABAC policies and so on, plus DB health stats. It runs read-only: summary queries on a reader (the writer if there is none), health queries on every instance. Large tables are estimated unless `--exact-counts` is set. It is not a DB copy: take a snapshot or `pg_dump` for that.

### On destroy

If `ExportSettings` has a destination, `deployment destroy` and `comparison destroy` export first when a test ran since the last export. `ExportOnDestroy` sets what happens if that fails:

- `best-effort` (default): destroy anyway.
- `required`: abort if a critical part failed.
- `off`: never export.

`--skip-export` bypasses it. `comparison run` also saves a DB summary per run under `<cluster>/runs/`.

## View

Needs Docker Compose.

```sh
ltctl results view ./exports/mycluster/20261207T101500Z
ltctl results view s3://my-bucket/prefix/mycluster/20261207T101500Z
ltctl results view --down <export>
```

Grafana gets the first free port from 23000, reused on reruns (`--port` to override); the URL is printed. No other service publishes a port, so nothing clashes with local Grafana, Prometheus, Loki or Postgres. The containers' Docker network uses a `198.18.x.0/24` subnet (one per port) instead of Docker's default `172.x`, which VPNs and Tailscale subnet routes often claim and make Grafana unreachable. If the URL still doesn't load, `view` warns after 60s: check `ip route get 198.18.<port mod 254>.2`. It shows the original dashboards plus "AWS (exported)" and "Mattermost summary". Re-running reloads only changed data.

## Caveats

- Performance Insights keeps 7 days, so export within a week.
- CloudWatch resolution degrades after 15 days.
- For older deployments, rerun `deployment create` to enable the new monitoring. Loki moves from `/tmp/loki` to `/var/lib/loki`.
- Missing IAM or Logs permissions at create time disable Enhanced Monitoring or PostgreSQL log export, with a warning.

## AWS permissions

- Export: `cloudwatch:ListMetrics`, `cloudwatch:GetMetricData`, `pi:ListAvailableResourceMetrics`, `pi:GetResourceMetrics`, `pi:DescribeDimensionKeys`, `pi:GetDimensionKeyDetails`, `logs:FilterLogEvents`, `logs:DescribeLogStreams`, `rds:DescribeDBInstances`, `rds:DescribeDBClusters`, `rds:DescribeDBClusterParameters`, `rds:DescribeDBParameters`, `rds:DescribeEvents`, `rds:DescribeDBLogFiles`, `rds:DownloadDBLogFilePortion`, `ec2:DescribeInstances`, `ec2:DescribeVolumes`, `sts:GetCallerIdentity`, `s3:PutObject`, `s3:GetObject`, `s3:ListBucket`, `s3:AbortMultipartUpload`.
- Create: `logs:CreateLogGroup`, `logs:PutRetentionPolicy`; `iam:GetRole`, `iam:CreateRole`, `iam:ListAttachedRolePolicies`, `iam:AttachRolePolicy`, `iam:PassRole` on `mattermost-loadtest-rds-monitoring` (a shared role, kept on destroy).
- View from S3: `s3:GetObject`, `s3:ListBucket`.
