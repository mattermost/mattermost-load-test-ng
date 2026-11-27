# Load-testing a self-managed Mattermost deployment (no AWS/Terraform)

## Who this is for

This repo's `ltctl deployment create` / `terraform_loadtest.md` workflow provisions a
whole Mattermost environment on AWS for you — app servers, database, proxy, agents,
Prometheus/Grafana — then runs a load test against what it just built.

This guide is for the opposite situation: **you already have a running Mattermost
instance** (for example, one deployed on Kubernetes, like the
[Mattermost-on-Kubernetes setup](https://github.com/mattermost/MM-k8s-setup)) and you
just want to point this tool's load-generating agents at it. None of the
Terraform/AWS deployer code is used in this workflow — only the `ltagent`, `ltapi` and
`ltcoordinator` binaries, which never assume AWS, a particular cloud, or a particular
database engine. They only ever talk to your Mattermost server over its normal
HTTP/WebSocket API, so it doesn't matter whether Mattermost's database is PostgreSQL,
pgEdge, Aurora, or anything else — the load-test tool never talks to the database
directly.

If you haven't already, skim [`coordinator.md`](coordinator.md) and
[`faq.md`](faq.md) to get familiar with the coordinator/agent/controller vocabulary and
the bounded-vs-unbounded distinction used below.

> **In a hurry?** [`examples/config/local-k8s`](../examples/config/local-k8s) has a
> `quickstart.sh` that does Steps 2-5 below for you — fill in five values and run one
> script. This guide is the step-by-step version of the same thing: worth reading at
> least once so you know what each step is actually doing and how to fix it when it
> doesn't go as planned.

## How this differs from the AWS/Terraform workflow

| | Terraform/AWS workflow | This workflow |
|---|---|---|
| Deploys Mattermost for you | Yes | No — you bring your own instance |
| Deploys agent machines for you | Yes (EC2) | No — you run `ltagent`/`ltapi` wherever you like |
| Deploys Prometheus/Grafana for you | Yes | No — you reuse whatever monitoring you already have (optional) |
| Tooling used | `ltctl` (needs `config/deployer.json`, Terraform state) | `ltagent`, `ltapi`, `ltcoordinator` directly (needs `config/config.json`, `config/coordinator.json`) |
| Config starting point | `examples/config/release`, `perfcomp`, etc. | [`examples/config/local-k8s`](../examples/config/local-k8s) |

## Architecture recap

```
   ltagent / ltapi  ──HTTP/WebSocket──▶  your Mattermost instance (any # of app replicas, any DB)
        ▲
        │ controls
   ltcoordinator  ──PromQL (optional)──▶  your Prometheus (optional)
```

- **Agents** (`ltagent`) are just Go processes that simulate real users clicking around
  Mattermost. They can run anywhere that has network access to your Mattermost URL —
  your laptop, a VM, a bastion host, a container — AWS is not required.
- **The coordinator** (`ltcoordinator`) manages a cluster of agents and, optionally,
  watches Prometheus to ramp the active user count up or down.
- **Prometheus is optional.** You need it only if you want the coordinator to
  auto-adjust load based on live health metrics (an *unbounded* test), or if you want
  to generate a before/after performance report afterwards. A fixed-size (*bounded*)
  test can be run with no Prometheus at all — see [Bounded vs. unbounded](#bounded-vs-unbounded-what-youll-actually-run).

## Prerequisites

1. **A running Mattermost instance** with a system admin account (email + password).
   It can have one app replica or many — see [One URL, any number of app replicas](#one-url-any-number-of-app-replicas-or-nodes) below.
2. **Two System Console settings enabled** on that instance, or the simulated users
   won't be able to self-register:
   - **Authentication → Signup → Enable Open Server**: `true`
   - **Authentication → Signup → Enable Account Creation**: `true`

   (These are standard Mattermost settings, set the same way regardless of how
   Mattermost itself is deployed — Kubernetes, VM, Docker Compose, etc.)
3. **Network access** from wherever you'll run `ltagent`/`ltapi`/`ltcoordinator` to
   that Mattermost URL. If Mattermost is only reachable inside a cluster or VPN, run
   the load-test tooling from a host that's also on that network (or inside the
   cluster itself, as a container with network access to the Mattermost
   `Service`/ingress).
4. **Go installed** (to `go run`/`go build` the tools) on that host, or a prebuilt
   release tarball if your environment is offline — see
   [Building once, running offline](#building-once-running-offline-air-gapped-environments).
5. *(Optional, recommended)* **A Prometheus server scraping Mattermost's `/metrics`
   endpoint.** Enable it under **Environment → Performance Monitoring** in the
   Mattermost System Console (see
   [Mattermost's own guide](https://docs.mattermost.com/administration-guide/scale/deploy-prometheus-grafana-for-performance-monitoring.html)).
   Whatever Prometheus stack you already run against your cluster is fine — this tool
   only needs a URL it can send PromQL queries to.

   One thing that's easy to miss: the `local-k8s` profile's `loadtest_*` queries
   (client-side request duration, client errors, timeouts) come from `ltapi`'s own
   `/metrics` endpoint — the **same port `ltapi` listens on** (default `4000`), not
   from anything inside your cluster. If your agents run outside the cluster (as
   recommended — see [Step 1](#step-1--get-the-tool-onto-a-host-that-can-reach-mattermost)),
   Prometheus needs a scrape target pointed at that agent host:port too, or those
   queries will just come back empty. The `mattermost_*` queries don't need this —
   they're scraped from Mattermost itself, which your existing monitoring already
   covers. This matters most if you plan to actually look at the `loadtest_*` queries
   in Grafana, or flip one of them to `"Alert": true` for an unbounded test (see
   [Bounded vs. unbounded](#bounded-vs-unbounded-what-youll-actually-run)) — for a
   bounded test with every query's `Alert` left `false`, it has no effect on the run
   itself.

## One URL, any number of app replicas (or nodes)

A question that comes up often: *"If I have multiple Mattermost app pods/nodes behind
a load balancer, do I still point the load-test tool at just one URL?"*

**Yes.** `ServerURL`/`WebSocketURL` should be the single public-facing URL of your
deployment — the ingress hostname, load balancer DNS name, or whatever sits in front
of your app replicas — exactly the same URL a real end user's browser would use.
Mattermost's own clustering handles spreading simulated users' requests and
WebSocket connections across however many app replicas are behind that URL; the
load-test tool never needs to know about individual pods/nodes.

### A caveat about `kubectl port-forward`

If your cluster isn't otherwise reachable, `kubectl port-forward svc/mattermost ...`
is the easiest way to get *a* URL to point at — but it's a single local tunnel, not a
real load-balanced path, and in testing it measurably dropped a slice of concurrent
connections before they ever reached Mattermost (visible as `not connected` errors in
`ltagent.log`, with nothing logged server-side for that user at all — i.e. the
request never arrived). It was fine for the few-user sanity check in
[Step 4](#step-4--sanity-check-connectivity-with-a-tiny-run), but became a real
source of noise once concurrency went into double digits. For
[Step 5](#step-5--run-the-bounded-test)'s actual bounded run, prefer a real network
path if one exists — a `NodePort`/`LoadBalancer` Service, or the ingress hostname
reachable directly over your network — and treat `port-forward` as a fallback only.
If you do have to use it and see `not connected` errors, check whether the
corresponding login ever shows up in Mattermost's own server logs before assuming
it's a Mattermost-side problem; if it never arrived, that's the tunnel dropping it,
not the server.

## Step 1 — Get the tool onto a host that can reach Mattermost

```bash
git clone https://github.com/mattermost/mattermost-load-test-ng
cd mattermost-load-test-ng
```

### Building once, running offline (air-gapped environments)

If the host that will run the load test has no internet access, build the binaries
first on a machine that does, then copy them over:

```bash
go build -o dist/ ./cmd/ltagent ./cmd/ltapi ./cmd/ltcoordinator ./cmd/ltctl
```

Copy the `dist/` binaries, the `config/` directory, and this repo's sample configs to
the offline host; from there on, replace every `go run ./cmd/X` command in this guide
with `./X` (e.g. `go run ./cmd/ltagent init` becomes `./ltagent init`, run from the
directory containing your edited `config.json`).

## Step 2 — Point the config at your deployment

Start from the [`local-k8s`](../examples/config/local-k8s) profile instead of the
default `config.sample.json`/`coordinator.sample.json` — it drops the AWS-specific
node-name assumptions described below.

```bash
cp examples/config/local-k8s/config.json config/config.json
cp examples/config/local-k8s/coordinator.json config/coordinator.json
```

Edit `config/config.json`:

- `ConnectionConfiguration.ServerURL` / `WebSocketURL` — your Mattermost URL (see
  [above](#one-url-any-number-of-app-replicas-or-nodes)).
- `ConnectionConfiguration.AdminEmail` / `AdminPassword` — a sysadmin account on that
  instance.
- `UsersConfiguration.MaxActiveUsers` — the fixed number of concurrent users for your
  bounded test.

Edit `config/coordinator.json`:

- `ClusterConfig.MaxActiveUsers` — must equal `UsersConfiguration.MaxActiveUsers` from
  `config.json` (times the number of agents, if you run more than one — see
  [`faq.md`](faq.md#how-many-users-does-an-agent-support)).
- `MonitorConfig.PrometheusURL` — your Prometheus URL, if you have one. If you don't,
  leave `MonitorConfig.Queries` as an empty array (it's fine either way for a bounded
  test — see below).

> **Why the sample coordinator config only has `mattermost_*`/`loadtest_*` queries:**
> the stock `config/coordinator.sample.json` shipped with this repo filters its CPU,
> memory and TCP-retransmission queries by `instance=~"app.*"` and `instance=~"proxy:9100"`
> — labels that come from the hostnames Terraform assigns to AWS instances. Those
> labels won't exist in your cluster. The `local-k8s` profile ships only the
> application-level queries (Mattermost's own `/metrics` and the agents' own
> self-reported `loadtest_*` metrics), which require no assumptions about your
> infrastructure. If you also want infra-level CPU/memory/TCP queries, see
> [Adding infrastructure-level health queries](#adding-infrastructure-level-health-queries-optional).

## Step 3 — Seed initial data

```bash
go run ./cmd/ltagent init
```

This creates the teams/channels described in `InstanceConfiguration` for simulated
users to join. It's meant to be a one-time step per target instance — running it
repeatedly against the same long-lived instance keeps adding new users to the same
small number of teams, and will eventually run into Mattermost's default 50-members-
per-team cap (see [Troubleshooting](#troubleshooting) for what that looks like). If
you do need fresh test data, either raise `InstanceConfiguration.NumTeams` first, or
start from a clean database.

## Step 4 — Sanity-check connectivity with a tiny run

Before scaling up, confirm the agent can actually log in and act against your
instance:

```bash
go run ./cmd/ltagent -n 5 -d 30
```

Runs 5 simulated users for 30 seconds. Watch `ltagent.log` (and your Mattermost
server logs) for errors — see [Troubleshooting](#troubleshooting) if anything looks
wrong before moving on.

## Step 5 — Run the bounded test

### Start the agent API server

```bash
go run ./cmd/ltapi
```

### Start the coordinator (in another terminal)

```bash
go run ./cmd/ltcoordinator
```

This ramps active users up to `ClusterConfig.MaxActiveUsers` and holds them there —
since every query in `MonitorConfig.Queries` has `"Alert": false`, nothing in the
coordinator will scale the user count back down. That's what makes this a *bounded*
test. (See [`faq.md`](faq.md#how-do-i-configure-a-test-to-be-bounded-or-unbounded) for
the full bounded-vs-unbounded rule, and the [Bounded vs. unbounded](#bounded-vs-unbounded-what-youll-actually-run)
section below for how to flip to unbounded if you ever want the coordinator to find a
breaking point automatically instead.)

To run more than one agent, add more entries to `ClusterConfig.Agents` in
`coordinator.json`, start an `ltapi` on each host, and divide `MaxActiveUsers` across
them.

### Stopping the test

Let it run for your desired duration, then stop it:

```bash
curl -X POST http://localhost:4000/coordinator/ltc0/stop
```

(Adjust the coordinator id/URL if you created it with a different id or on a
different `ltapi` host — see [`local_loadtest.md`](local_loadtest.md) for the full set
of `ltapi` endpoints for creating/running/stopping agents and coordinators.)

## Bounded vs. unbounded: what you'll actually run

- **Bounded** (what the `local-k8s` profile is set up for): a fixed number of users,
  held steady, so you can observe how the system behaves under a known load. This is
  what `MonitorConfig.Queries[*].Alert: false` (or an empty `Queries` array) gives you.
- **Unbounded**: the coordinator keeps adding users until a query crosses its
  `Threshold`, then backs off — used to estimate the *maximum* concurrent users your
  deployment supports. To switch, set `Alert: true` on the queries you want to gate on
  and give them realistic `Threshold` values for your environment.

Either way, keeping Prometheus wired up — even with every query's `Alert` set to
`false` — is still useful: you (or Grafana) can watch the same PromQL expressions
live during the bounded run to decide by eye whether the system is healthy, without
having the coordinator act on them automatically.

## Adding infrastructure-level health queries (optional)

If you want CPU/memory/TCP-level visibility (or want to make those gate an unbounded
test), merge entries from
[`examples/config/local-k8s/optional-infra-queries.snippet.json`](../examples/config/local-k8s/optional-infra-queries.snippet.json)
into `coordinator.json`'s `MonitorConfig.Queries` array, after replacing the
placeholder label selectors with values from your own monitoring stack. Since your
Prometheus setup is your own, there's no single correct label to hardcode — find
yours with whichever of these is available in your stack:

- **If node-exporter is scraped**: open your Prometheus UI's `/targets` page (or run
  `label_values(node_cpu_seconds_total, instance)` in the Prometheus graph/explore
  view) to see what the `instance` label actually looks like for your Mattermost
  nodes, then use that in place of `REPLACE_WITH_YOUR_APP_NODE_LABEL_REGEX`.
- **If you only have container/pod metrics (cAdvisor + kube-state-metrics)**: use
  `label_values(kube_pod_info{namespace="<your-namespace>"}, pod)` to find your
  Mattermost pods' name pattern, then use that regex and your namespace in place of
  `REPLACE_WITH_YOUR_NAMESPACE` / `REPLACE_WITH_YOUR_APP_POD_REGEX`.
- **If you're not sure what's scraped at all**: `curl <your-prometheus>/api/v1/label/__name__/values`
  lists every metric name Prometheus currently has data for — grep that for `node_`
  or `container_` to see what's available.

This step is genuinely optional — it has no bearing on whether the test itself is
bounded or unbounded (that's controlled purely by `Alert`), it only adds visibility
into infrastructure resource usage alongside the application-level metrics.

## Analyzing results afterwards

`ltctl report generate`/`compare` also work without a Terraform deployment — pass
`--prometheus-url` explicitly instead of letting it default to a Terraform-managed
Prometheus:

```bash
go run ./cmd/ltctl report generate --output=run1.out --label=run1 \
  --prometheus-url http://<your-prometheus>:9090 \
  "<test start, UTC>" "<test end, UTC>"
```

See [`compare.md`](compare.md) for the full report-generation and comparison workflow,
including how to pick a stable (non-ramp-up) time window.

## Troubleshooting

- **Simulated users fail to log in / register**: re-check **Enable Open Server** and
  **Enable Account Creation** in the System Console (see
  [Prerequisites](#prerequisites)).
- **Can't reach Mattermost at all**: confirm whatever host is running `ltagent` can
  resolve and reach `ServerURL` — e.g. `curl -v <ServerURL>/api/v4/system/ping`. If
  Mattermost is only reachable inside your cluster's network, run the load-test
  tooling from a host/container on that same network rather than from the public
  internet.
- **Prometheus queries return no data**: confirm Performance Monitoring is enabled on
  the Mattermost instance (`curl <ServerURL:metrics-port>/metrics` should return
  `mattermost_*` lines), and that your Prometheus is actually scraping that endpoint
  (check its `/targets` page).
- **`not connected` errors in `ltagent.log`, with users never getting a `user_id`
  logged**: see [the `kubectl port-forward` caveat](#a-caveat-about-kubectl-port-forward)
  above — this is almost always the tunnel dropping a connection before it reaches
  Mattermost, not a Mattermost problem. Confirm by checking whether the matching
  login request shows up at all in Mattermost's own server logs.
- **`Unable to create the new team membership because the team has reached its
  maximum capacity`**, or the related **`weights frequency sum cannot be zero`**
  error from `joinTeam`: your simulated users have filled every team up to
  Mattermost's default 50-members-per-team limit — typically from running
  `ltagent init` or bounded tests repeatedly against the same instance (see
  [Step 3](#step-3--seed-initial-data)). Either raise
  `InstanceConfiguration.NumTeams` so there's enough team capacity for
  `MaxActiveUsers`, raise `TeamSettings.MaxUsersPerTeam` on the Mattermost instance
  itself, or start the test against a clean database.
- For anything else, see the general [`faq.md`](faq.md#troubleshooting) and increase
  `LogSettings.FileLevel` to `"DEBUG"` in `config.json` for more detail in
  `ltagent.log`.

## Reference

- [`coordinator.md`](coordinator.md) — how the coordinator's feedback loop works.
- [`config/config.md`](config/config.md) / [`config/coordinator.md`](config/coordinator.md) — full field-by-field config reference.
- [`local_loadtest.md`](local_loadtest.md) — the full set of `ltapi` HTTP endpoints used above.
- [`faq.md`](faq.md) — bounded vs. unbounded, agent sizing, general troubleshooting.
- [`compare.md`](compare.md) — generating and comparing load-test reports.
- [`examples/config/local-k8s`](../examples/config/local-k8s) — the starter config profile used throughout this guide.
