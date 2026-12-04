# Load-testing a self-managed Mattermost deployment (no AWS/Terraform)

For when you already have a running Mattermost instance (Kubernetes, bare metal, Docker
Compose, anything) and just want to point this tool's agents at it, without this repo's
Terraform/AWS deployer. Every test run creates real, permanent data on that instance
(section 4).

New to the coordinator/agent/controller vocabulary, or bounded vs. unbounded tests? Skim
[`coordinator.md`](coordinator.md) and [`faq.md`](faq.md) first.

## 1. How this works here

Only `ltagent`, `ltapi`, and `ltcoordinator` are used; none of the Terraform/AWS deployer
(`ltctl`) is needed, and nothing here cares what database Mattermost uses, since the
load-test tool only talks to Mattermost's own HTTP/WebSocket API.

1. **You** configure `config/config.json`/`config/coordinator.json` with your Mattermost
   URL and admin credentials, either through the `self-managed` profile's `quickstart.sh`
   or by hand (section 3).
2. **`ltagent`** seeds the teams and channels simulated users will join, then drives those
   users through Mattermost's own API: logging in, browsing, posting.
3. **`ltcoordinator`**, driven through `ltapi`'s HTTP API, ramps the number of active
   simulated users up. It holds steady for a bounded test, or keeps adding users until a
   health query misbehaves for an unbounded one (section 1.1).
4. **Prometheus** *(optional)* scrapes `ltapi`'s and Mattermost's own `/metrics`, feeding
   both the coordinator's live health queries and any report you generate afterward
   (section 5).
5. **You** confirm the run behaved as expected and decide what to do with the data it
   created, since nothing here removes that automatically (section 4, section 6).

### 1.1 Bounded vs. unbounded: choosing your test mode

| | Bounded (default) | Unbounded |
|---|---|---|
| What it does | Ramps straight to a fixed user count and holds | Keeps adding users until a query crosses its `Threshold`, then backs off |
| Use it to | Observe behavior under known, steady load | Find the *maximum* users your deployment supports |
| Requires | Nothing extra | A reachable Prometheus scraping `ltapi`'s `/metrics` |
| Config file | [`coordinator.bounded.json`](../examples/config/self-managed/coordinator.bounded.json) — every `MonitorConfig.Queries` entry has `Alert: false` | [`coordinator.unbounded.json`](../examples/config/self-managed/coordinator.unbounded.json) — queries that should gate the test have `Alert: true`, with realistic `Threshold`s for your environment |
| Via `quickstart.sh` | Default | Set `MM_TEST_MODE=unbounded` in `vars.env` (needs `MM_PROMETHEUS_URL` reachable) |

A few things worth knowing about both modes:

- **Tune `Threshold` values to your environment:** the shipped numbers in
  `coordinator.unbounded.json` are generic starting points, not tuned to any specific
  deployment.
- **Prometheus stays useful either way,** even with every `Alert` set to `false`: you can
  still watch the same queries live in Grafana to judge system health by eye.
- **`MinIntervalSec` (`60` as shipped) is a one-time grace period,** not a recurring
  interval between checks: no queries run until it elapses after the coordinator
  *starts*, then every check runs every query with no further throttling. This keeps a
  noisy ramp-up (error rates and latency are naturally rough while users are still
  connecting from 0) from immediately reading as unhealthy and triggering a back-off in
  an unbounded test.

### 1.2 Running online vs. air-gapped

| | Host has Go + network access | Air-gapped host |
|---|---|---|
| Setup | Nothing extra; `go run` resolves dependencies live | Build binaries elsewhere, copy `dist/` over (below) |
| Running `ltagent`/`ltapi` | `go run ./cmd/ltagent ...` | `./dist/ltagent ...`, run from the parent folder, not from inside `dist/` |
| Via `quickstart.sh` | Works as-is | Set `MM_DIST_DIR` in `vars.env` (below) |

Build on a machine with internet access, then copy the binaries over:

```bash
go build -o dist/ ./cmd/ltagent ./cmd/ltapi ./cmd/ltcoordinator ./cmd/ltctl
```

Copy `dist/`, `config/`, and this repo's sample configs to the offline host, in the same
parent folder. The offline host has no Go or network access to resolve dependencies, so
`go run ./cmd/X` won't work there. Use the binaries instead, and run them from that parent
folder rather than from inside `dist/`, since they look for
`config/config.json`/`config/coordinator.json` relative to the current directory:

```bash
./dist/ltagent init
./dist/ltagent -n 5 -d 30
./dist/ltapi
```

Silent failure mode: a missing config doesn't error, it just falls back to blank
defaults. If you see `Error: ... unable to extract the semver-compatible version from the
string ""`, that's this, not an actual connectivity problem.

Using `quickstart.sh`? Set `MM_DIST_DIR=dist` in `vars.env` instead; it swaps in
`dist/ltagent`/`dist/ltapi` for `go run` automatically. A relative value resolves against
the repo root, not `vars.env`'s own directory. Use an absolute path to avoid ambiguity.

## 2. Prerequisites

1. A running Mattermost instance with a system admin account (email + password).
2. **Enable Open Server and Enable Account Creation:** in its System Console,
   Authentication → Signup, both set to `true`. Without these, simulated users can't
   register.
3. Network access from wherever you'll run the tooling to that Mattermost URL. If
   Mattermost is only reachable inside a cluster/VPN, run the tooling from a host (or
   container) on that same network.
4. Go installed, or a prebuilt binary if the test host is offline (section 1.2).
5. *(Optional)* A Prometheus server, needed for an unbounded test (section 1.1) or for
   generating a report afterward (section 5). A report needs more: Mattermost's own
   `/metrics` scraped too, via Environment → Performance Monitoring in the System Console
   ([Mattermost's guide](https://docs.mattermost.com/administration-guide/scale/deploy-prometheus-grafana-for-performance-monitoring.html)).

**Do not point this at a production instance.** Every run creates real teams, channels,
and users on whatever `ServerURL` you give it, and nothing in this tool removes them
afterward (section 4). Use a disposable instance, or be ready to clean up by hand
(section 6).

## 3. Configure

### 3.1 Quickstart (via `quickstart.sh`)

```bash
git clone https://github.com/mattermost/mattermost-load-test-ng
cd mattermost-load-test-ng/examples/config/self-managed
cp vars.env.sample vars.env
$EDITOR vars.env   # ServerURL, admin email/password, target user count
./quickstart.sh
```

This renders your config, checks the prerequisites above, seeds data, runs a sanity
check, then starts the test (section 4) and holds it until you stop it.

On an air-gapped host, set `MM_DIST_DIR` in `vars.env` instead of configuring by hand
below (section 1.2).

### 3.2 Configure by hand

> Already ran `quickstart.sh`? It did this for you from `vars.env`, so skip to section 4.

```bash
git clone https://github.com/mattermost/mattermost-load-test-ng
cd mattermost-load-test-ng
cp examples/config/self-managed/config.json config/config.json
cp examples/config/self-managed/coordinator.bounded.json config/coordinator.json
```

In `config/config.json`, set:

| Field | Value |
|---|---|
| `ConnectionConfiguration.ServerURL` / `WebSocketURL` | Your Mattermost URL |
| `ConnectionConfiguration.AdminEmail` / `AdminPassword` | A sysadmin account on that instance |
| `UsersConfiguration.MaxActiveUsers` | Fixed concurrent-user count for the bounded test |

Point `ServerURL`/`WebSocketURL` at the single public-facing URL of your deployment:
ingress hostname, load balancer DNS, whatever a real user's browser would use.
Mattermost's own clustering spreads requests and WebSocket connections across however
many app replicas sit behind that URL; the load-test tool never needs to know about
individual pods or nodes.

In `config/coordinator.json`, set:

| Field | Value |
|---|---|
| `ClusterConfig.MaxActiveUsers` | Must equal `config.json`'s `MaxActiveUsers` (× number of agents, if more than one; see [`faq.md`](faq.md#how-many-users-does-an-agent-support)) |
| `MonitorConfig.PrometheusURL` | Your Prometheus URL, if you have one (fine to leave as-is otherwise) |

The `self-managed` profile's `coordinator.bounded.json`/`coordinator.unbounded.json` only
query `mattermost_*`/`loadtest_*` metrics, with no assumptions about your infrastructure's
labels or node names, unlike the repo's AWS-oriented sample configs. To add CPU/memory/
network queries for your own infrastructure, see section 4.2.

## 4. Run the test

Everything in this section creates real, permanent data on your Mattermost instance:
simulated users, teams, and channels that this tool never removes (section 2). The
"Before" steps below are safe to repeat; once you reach "During," every run adds more of
that data.

**Before the test (safe to repeat):**

1. Seed initial data:

   ```bash
   go run ./cmd/ltagent init
   ```

   Creates the teams/channels from `InstanceConfiguration` for simulated users to join.
   Safe to re-run, since it checks whether this instance was already seeded and does
   nothing if so (logs `init already done`).

   The `self-managed` profile's `NumPosts`/`NumReactions` both ship at `0`, so this
   leaves every channel empty, which can skew results relative to a production-scale
   database. Depending on how much that matters for your test:

   - **A moderate, realistic amount:** copy the non-zero values from
     [examples/config/browser/json/config.json](../examples/config/browser/json/config.json)
     (`NumPosts: 1000`, `NumReactions: 50`, `NumAdmins: 1`) into your own `config.json`
     before running `init`.
   - **A true production-sized dataset:** generate one against this same instance with
     the `gencontroller` (see [`generating_data.md`](generating_data.md)) and restore the
     resulting dump with your own database tooling. That doc's own dump-restore
     convenience (`DBDumpURL`/`S3BucketDumpURI`) is Terraform/comparison-specific and
     doesn't apply here.

2. Sanity-check connectivity:

   ```bash
   go run ./cmd/ltagent -n 5 -d 30
   ```

   Runs 5 simulated users for 30 seconds. Check `ltagent.log` for errors before scaling
   up. A `not connected` or `memstore: channel store is empty` error or two here is
   expected noise from users racing to connect in a short window; it's a different thing
   from the sustained version that signals a real problem (section 6).

**During the test:**

1. Start `ltapi`:

   ```bash
   go run ./cmd/ltapi
   ```

2. In another terminal, create and start the coordinator through `ltapi`'s HTTP API:

   ```bash
   curl -X POST "http://localhost:4000/coordinator/create?id=ltc0" \
     -d "{\"CoordinatorConfig\": $(cat config/coordinator.json), \"LoadTestConfig\": $(cat config/config.json)}"
   curl -X POST http://localhost:4000/coordinator/ltc0/run
   ```

   Running `go run ./cmd/ltcoordinator` directly also works, but it has no `stop`
   endpoint (you'd have to Ctrl-C it), and its own `/metrics` won't reflect the run; only
   `ltapi`'s does. Use the API form above if you want either of those.

3. This ramps up to `ClusterConfig.MaxActiveUsers` and holds, since every query in
   `MonitorConfig.Queries` has `"Alert": false` (a *bounded* test), or hunts for the
   maximum your deployment supports if you configured unbounded (section 1.1).

   One agent host can only drive so many simulated users (~2000 on a 4 vCPU/8GB box; see
   [`faq.md`](faq.md#how-many-users-does-an-agent-support)) before its own CPU/network
   becomes the bottleneck instead of Mattermost's. For more than that, see section 4.1.

4. Confirm it's actually working: `curl http://localhost:4000/coordinator/ltc0/status`
   (or tailing `ltcoordinator.log`) should show `active_users` climbing toward (bounded)
   or converging near (unbounded) your target, with `errors` not climbing in lockstep.

**After the test:**

1. Stop it:

   ```bash
   curl -X POST http://localhost:4000/coordinator/ltc0/stop
   ```

2. The teams, channels, and simulated users this run created are still on your
   Mattermost instance. See section 6 if that's a problem (repeated runs eventually hit
   Mattermost's per-team member cap).

### 4.1 Scaling beyond one agent host (only when you need more than ~2000 users)

Add entries to `config/coordinator.json`'s `ClusterConfig.Agents`, start `ltapi` on each
host, and divide `MaxActiveUsers` across them. See [`local_loadtest.md`](local_loadtest.md)
for the full set of `ltapi` endpoints.

### 4.2 Adding infrastructure-level health queries (optional)

`coordinator.bounded.json`/`coordinator.unbounded.json` only cover application-level health:
Mattermost's and the agent's own metrics. Nothing covers the CPU, memory, or network of
the machines running Mattermost.

[`optional-infra-queries.snippet.json`](../examples/config/self-managed/optional-infra-queries.snippet.json)
has ready-made PromQL for the two most common setups, each with a placeholder label to
fill in:

| | node-exporter (VMs/bare metal) | cAdvisor + kube-state-metrics (Kubernetes) |
|---|---|---|
| Covers | CPU, memory, TCP retransmission | CPU, memory |
| Find the label value | Prometheus's `/targets` page, or `curl -G <PROMETHEUS_URL>/api/v1/label/instance/values --data-urlencode 'match[]=node_cpu_seconds_total'` | `curl -G <PROMETHEUS_URL>/api/v1/label/pod/values --data-urlencode 'match[]=kube_pod_info{namespace="<NAMESPACE>"}'` |
| Extra step | None | Memory query also needs the exact container name: `kubectl get pod <POD> -o jsonpath='{.spec.containers[*].name}'` or `curl -G <PROMETHEUS_URL>/api/v1/label/container/values --data-urlencode 'match[]=kube_pod_container_info{namespace="<NAMESPACE>"}'` |

These are real Prometheus API calls, not Grafana's `label_values(...)` template syntax,
which only works inside Grafana itself. Not sure what's scraped at all?
`curl <PROMETHEUS_URL>/api/v1/label/__name__/values` lists every metric name available.

1. Replace the `REPLACE_WITH_...` placeholders in whichever queries match your setup. If
   the cAdvisor CPU/memory queries come back empty despite
   `kube_pod_container_resource_limits` having data, your cluster's
   `container_cpu_usage_seconds_total`/`container_memory_working_set_bytes` likely
   carries no `container` label at all (some kubelet/cAdvisor versions report pod-level
   totals only); drop that query's `container` matcher.
2. Copy the query objects into `MonitorConfig.Queries`:
   - **Via `quickstart.sh`:** add them to the profile template
     (`coordinator.bounded.json` or `coordinator.unbounded.json`, whichever `MM_TEST_MODE`
     selects) *before* running it, since `render-config.py` rebuilds `config/coordinator.json`
     from that template on every run, overwriting hand-edits made to it directly.
   - **Configured by hand (section 3.2):** add them to `config/coordinator.json` instead,
     the file `ltcoordinator` actually reads; editing the profile template after you've
     already copied it there has no effect until you copy it again.

These only add visibility; bounded vs. unbounded stays controlled purely by each query's
own `Alert` value (`false` as shipped; flip to `true` to have it gate an unbounded test
too, per section 1.1).

## 5. Analyzing results (optional)

`ltctl report generate`/`compare` work without a Terraform deployment too: pass
`--prometheus-url` explicitly. This reads Mattermost's own metrics specifically
(`mattermost_db_store_time_*`/`mattermost_api_time_*`), not `loadtest_*`, and it fails
outright if Performance Monitoring was never enabled or scraped, even if the test itself
ran fine:

```bash
go run ./cmd/ltctl report generate --output=run1.out --label=run1 \
  --prometheus-url <PROMETHEUS_URL> \
  "<TEST_START_UTC>" "<TEST_END_UTC>"
```

The start/end times are parsed as **UTC**, regardless of your local timezone; there's no
offset or zone suffix to pass. Give it your local test's start/end converted to UTC, not
the local wall-clock time. Get the window wrong and it fails the same way as Performance
Monitoring never having been enabled: `matrix has length = 0`, with no hint that the real
problem is the time window.

See [`compare.md`](compare.md) for the full workflow, including picking a stable
(non-ramp-up) time window.

## 6. If something fails

There is no rollback for the teams, channels, and simulated users a run creates: this
tool never removes them. If you ran against the wrong instance, the only fix is manual
cleanup or starting from a fresh database.

1. **Users fail to log in / register:** re-check **Enable Open Server** and **Enable
   Account Creation** (section 2).
2. **Can't reach Mattermost at all:** `curl -v <SERVER_URL>/api/v4/system/ping` from the
   host running `ltagent`. If Mattermost is only reachable inside a cluster/VPN, run the
   tooling from a host on that same network.
3. **Sustained `not connected` errors, users never getting a `user_id`:** check whether
   the matching login ever shows up in Mattermost's own server logs. If it never
   arrived, something between the agent and Mattermost (a tunnel, proxy, or network
   path) is dropping it, not the server itself.
4. **Prometheus queries return no data:** confirm `/metrics` on Mattermost returns
   `mattermost_*` lines, and that Prometheus is scraping it (check `/targets`). For the
   `loadtest_*` queries specifically: those come from `ltapi`'s own `/metrics` endpoint
   (same port as the API, default `4000`), not from Mattermost. If your agents run
   outside the cluster, Prometheus needs a scrape target for that host:port too. This
   only matters for an unbounded test or for watching those queries in Grafana; a bounded
   test with `Alert: false` doesn't need it.
5. **`error while querying Prometheus: ... vector has length = 0` flooding
   `ltcoordinator.log`:** often not a problem. A percentage-style query (5xx rate,
   timeout rate) returns *no data at all*, not `0`, when there have been zero matching
   events so far, which is the normal state early in a healthy run. The coordinator
   treats a query it can't evaluate as "no alert," so on its own this doesn't trigger a
   back-off. If it never clears up once the run has real traffic, it's the previous item
   instead.
6. **`Unable to create the new team membership because the team has reached its maximum
   capacity`:** simulated users have filled every team to Mattermost's default
   50-members-per-team limit, usually from running tests against the same instance
   repeatedly (each run adds a fresh batch of users that stick around; section 4). Raise
   `InstanceConfiguration.NumTeams`, raise `TeamSettings.MaxUsersPerTeam` on the
   Mattermost instance, or start from a clean database.
7. **`ltctl report generate` returns `matrix has length = 0` even though Performance
   Monitoring is enabled and scraping fine:** check the start/end times you passed; see
   the UTC note in section 5.
8. **Anything else:** see [`faq.md`](faq.md#troubleshooting) and set
   `LogSettings.FileLevel` to `"DEBUG"` in `config.json` for more detail in
   `ltagent.log`.

## 7. Reference

- [`coordinator.md`](coordinator.md) — the coordinator's feedback loop.
- [`config/config.md`](config/config.md) / [`config/coordinator.md`](config/coordinator.md) — full config reference.
- [`local_loadtest.md`](local_loadtest.md) — the full set of `ltapi` HTTP endpoints.
- [`faq.md`](faq.md) — bounded vs. unbounded, agent sizing, troubleshooting.
- [`compare.md`](compare.md) — generating and comparing load-test reports.
- [`examples/config/self-managed`](../examples/config/self-managed) — the config profile and `quickstart.sh` used throughout this guide.
