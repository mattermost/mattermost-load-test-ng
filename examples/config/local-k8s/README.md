# Self-managed / Kubernetes starter profile

A starter config set for load-testing a Mattermost instance you've already deployed
yourself (Kubernetes, bare metal, Docker Compose, etc.), without using this repo's
Terraform/AWS deployer. See the full walkthrough at
[`docs/non_aws_loadtest.md`](../../../docs/non_aws_loadtest.md).

## Quickstart

If you just want to point this at your Mattermost instance and go, fill in five
values and run one script instead of hand-editing JSON in two places:

```bash
cd examples/config/local-k8s
cp vars.env.sample vars.env
$EDITOR vars.env    # ServerURL, WebSocketURL, admin creds, target user count
./quickstart.sh
```

This renders `config/config.json`/`config/coordinator.json` from `vars.env`, runs
`preflight-check.py` (confirms Mattermost is reachable, open signup is on, the admin
login works, and — only if your config is set up to be unbounded — that Prometheus is
reachable too), then runs `ltagent init`, a tiny sanity-check, and starts a bounded
test, leaving it running until you press Ctrl-C. Each piece also works standalone:

- `render-config.py vars.env [output-dir]` — just render the config files.
- `preflight-check.py config.json [coordinator.json]` — just run the checks.

This is the fast path; [`docs/non_aws_loadtest.md`](../../../docs/non_aws_loadtest.md)
is the explained, step-by-step version of the same thing, worth reading once so you
know what to do when something goes wrong.

## Files

- **`config.json`** — `ltagent`/`ltapi` configuration. Edit `ConnectionConfiguration` to
  point at your Mattermost deployment's public URL (e.g. the ingress hostname), and set
  `UsersConfiguration.MaxActiveUsers` to your target fixed user count for the test.
- **`coordinator.json`** — `ltcoordinator` configuration, pre-set for a **bounded** test:
  every `MonitorConfig.Queries` entry has `"Alert": false`, so the coordinator ramps
  straight up to `ClusterConfig.MaxActiveUsers` without auto-scaling users down. The
  queries themselves only reference `mattermost_*`/`loadtest_*` metrics, which any
  Mattermost instance with [Performance Monitoring](https://docs.mattermost.com/administration-guide/scale/deploy-prometheus-grafana-for-performance-monitoring.html)
  enabled exposes, regardless of what's underneath it (Kubernetes, VMs, database
  engine, etc.) — nothing here assumes AWS-style node names.
- **`optional-infra-queries.snippet.json`** — infrastructure-level health queries
  (CPU/memory/TCP retransmission) you can merge into `coordinator.json`'s
  `MonitorConfig.Queries` array *if* you want the coordinator (or Grafana) to also
  watch node/pod resource usage. These are commented out of the main file on purpose:
  the right label selector depends entirely on your own cluster's monitoring stack.
  See the guide for how to find the right values for yours.
- **`vars.env.sample`** / **`render-config.py`** / **`preflight-check.py`** /
  **`quickstart.sh`** — the Quickstart tooling above.

## Turning this into an unbounded test

Flip any query's `"Alert"` to `true` (and give it a realistic `Threshold`) to let the
coordinator automatically back off users when that query misbehaves — see
[`docs/faq.md`](../../../docs/faq.md#how-do-i-configure-a-test-to-be-bounded-or-unbounded).
