# Self-managed deployment starter profile

A starter config set for load-testing a Mattermost instance you've already deployed
yourself (Kubernetes, bare metal, Docker Compose, etc.), without using this repo's
Terraform/AWS deployer. See the full walkthrough at
[`docs/non_aws_loadtest.md`](../../../docs/non_aws_loadtest.md).

## Quickstart

If you just want to point this at your Mattermost instance and go, fill in five
values and run one script instead of hand-editing JSON in two places:

```bash
cd examples/config/self-managed
cp vars.env.sample vars.env
$EDITOR vars.env    # ServerURL, WebSocketURL, admin creds, target user count
./quickstart.sh
```

This renders `config/config.json`/`config/coordinator.json` from `vars.env` (bounded
by default; set `MM_TEST_MODE=unbounded` for the other kind), runs
`preflight-check.py` (confirms Mattermost is reachable, open signup is on, the admin
login works, and — only for an unbounded test — that Prometheus is reachable too),
then runs `ltagent init`, a tiny sanity-check, and starts the test, leaving it running
until you press Ctrl-C. Each piece also works standalone:

- `render-config.py vars.env [output-dir]` — just render the config files.
- `preflight-check.py config.json [coordinator.json]` — just run the checks.

This is the fast path; [`docs/non_aws_loadtest.md`](../../../docs/non_aws_loadtest.md)
is the explained, step-by-step version of the same thing, worth reading once so you
know what to do when something goes wrong.

## Files

- **`config.json`** — `ltagent`/`ltapi` configuration. Edit `ConnectionConfiguration` to
  point at your Mattermost deployment's public URL (e.g. the ingress hostname), and set
  `UsersConfiguration.MaxActiveUsers` to your target fixed user count for the test.
- **`coordinator.bounded.json`** — `ltcoordinator` configuration, pre-set for a **bounded**
  test: every `MonitorConfig.Queries` entry has `"Alert": false`, so the coordinator ramps
  straight up to `ClusterConfig.MaxActiveUsers` without auto-scaling users down. The
  queries themselves only reference two metric sources, neither tied to what's underneath
  your deployment (Kubernetes, VMs, database engine, etc.), so nothing here assumes
  AWS-style node names: `mattermost_*`, from Mattermost's own
  [Performance Monitoring](https://docs.mattermost.com/administration-guide/scale/deploy-prometheus-grafana-for-performance-monitoring.html)
  `/metrics` endpoint, and `loadtest_*`, from `ltapi`'s own `/metrics` endpoint (same port
  as its API, default `4000`) — Prometheus needs a scrape target for *both*, not just
  Mattermost's; see [`docs/non_aws_loadtest.md`](../../../docs/non_aws_loadtest.md#6-if-something-fails)
  if those queries come back empty.
- **`coordinator.unbounded.json`** — the same queries with `"Alert": true`, for an
  **unbounded** test (see below). Edit its `Threshold` values to match what
  "unhealthy" actually means for your deployment — the shipped numbers are generic
  starting points, not tuned to any specific environment.
- **`optional-infra-queries.snippet.json`** — infrastructure-level health queries
  (CPU/memory/TCP retransmission) you can merge into the `MonitorConfig.Queries` array of
  whichever coordinator file you're using (`coordinator.bounded.json` or
  `coordinator.unbounded.json`) *if* you want the coordinator (or Grafana) to also watch
  node/pod resource usage. These are commented out of the main file on purpose: the right
  label selector depends entirely on your own cluster's monitoring stack. See the guide
  for how to find the right values for yours.
- **`vars.env.sample`** / **`render-config.py`** / **`preflight-check.py`** /
  **`quickstart.sh`** — the Quickstart tooling above.

## Turning this into an unbounded test

**Via `quickstart.sh`**: set `MM_TEST_MODE=unbounded` in `vars.env` (requires
`MM_PROMETHEUS_URL` to be set and reachable). `render-config.py` will use
`coordinator.unbounded.json` instead of `coordinator.bounded.json` as its base.

**By hand**: copy `coordinator.unbounded.json` to `config/coordinator.json` instead
of `coordinator.bounded.json`, or just flip any query's `"Alert"` to `true` yourself.
Either way, tune the `Threshold` values to your environment before relying on the
result; see
[`docs/faq.md`](../../../docs/faq.md#how-do-i-configure-a-test-to-be-bounded-or-unbounded).

## Running this offline (air-gapped)

Build the binaries **from the repo root** on a machine with internet access
(`go build -o dist/ ./cmd/ltagent ./cmd/ltapi ./cmd/ltcoordinator ./cmd/ltctl`), copy
`dist/`, `config/`, and this profile over, then set `MM_DIST_DIR=dist` in `vars.env` —
`quickstart.sh` will use those binaries instead of `go run`, which needs no Go
toolchain or network access on the offline host itself. `dist` here is resolved
against the repo root, not against this `vars.env`'s own directory — use an absolute
path instead if `dist/` lives somewhere else. See "Running online vs. air-gapped" in
[`docs/non_aws_loadtest.md`](../../../docs/non_aws_loadtest.md#12-running-online-vs-air-gapped)
for the directory layout this depends on.
