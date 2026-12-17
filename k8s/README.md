# Kubernetes Load-Test Harness (Tiers 1 & 2)

Cluster-agnostic Kubernetes harness for running `mattermost-load-test-ng` at **Tier 1 (500 active users)** and **Tier 2 (2,000 active users)** without AWS Terraform, SSH, or systemd. The existing `ltctl` EC2 workflow is unchanged.

## Architecture

The core harness installs only load-test workloads into a dedicated namespace (default `mattermost-loadtest`):

- **`lt-agent` `StatefulSet`** (`ltapi -p 4000` behind a headless `Service`): exposes `/metrics` for Prometheus scraping and derives per-pod `LT_USER_OFFSET = ordinal * usersPerPod` automatically.
- **`lt-coordinator` `Job`**: injects credentials from a Kubernetes `Secret`, waits for all `lt-agent` pods, and drives the bounded load test via `ltcoordinator`.
- **Optional `lt-seed` `Job`** (`--seed`) and **optional `ServiceMonitor`** (`--service-monitor`).

It never provisions cluster infrastructure and never deploys the Mattermost server under test (deploy Mattermost separately with the Mattermost Helm chart or Operator).

## Required Cluster Features

The core harness assumes no specific Kubernetes distribution (no `local-path` StorageClass, no Traefik, no EKS/cloud annotations). Any conformant cluster works as long as it provides:

1. **Ability to create a namespace** (or pre-create `mattermost-loadtest` and pass `--namespace`).
2. **A reachable Mattermost service** from pods in the load-test namespace (`--site-url`).
3. **A default `StorageClass`** (only required when `snapshots.enabled=true` to provision the snapshot PVC).

Optional: Prometheus scraping pod annotations (`prometheus.io/scrape: "true"`) or Prometheus Operator CRDs if enabling `--service-monitor`.

## Build the Container Image (`Dockerfile.k8s`)

```bash
docker build -f Dockerfile.k8s -t mattermost/mattermost-load-test-ng:k8s-latest .
```

For airgapped environments, override `BUILDER_IMAGE` and `RUNTIME_IMAGE` with digest-pinned internal mirror images and pass `--image-registry <mirror>` to the runner.

## Running Tier 1 (500 Active Users) on Any Conformant Cluster

Export credentials via environment variables (stored in a Kubernetes `Secret`; never committed):

```bash
export MM_ADMIN_EMAIL="sysadmin@example.com"
export MM_ADMIN_PASSWORD="<admin-password>"
export MM_DB_DSN="postgres://mmuser:<db-password>@postgres.mattermost.svc.cluster.local:5432/mattermost?sslmode=disable"

./k8s/k8s-lt-runner.sh \
  --kubeconfig "${KUBECONFIG}" \
  --context "$(kubectl config current-context)" \
  --tier tier1 \
  --site-url "http://mattermost.mattermost.svc.cluster.local:8065" \
  --mm-namespace mattermost \
  --prometheus-url "http://prometheus-operated.monitoring.svc.cluster.local:9090"
```

To run **Tier 2 (2,000 active users, 2 `lt-agent` pods with offsets 0 and 1000)**, pass `--tier tier2`.

## Kind Self-Test (Tier 1 Inner Loop)

```bash
# 1. Create a local kind cluster and load the harness image
kind create cluster --name lt-selftest
docker build -f Dockerfile.k8s -t mattermost/mattermost-load-test-ng:k8s-latest .
kind load docker-image mattermost/mattermost-load-test-ng:k8s-latest --name lt-selftest

# 2. Deploy Mattermost separately into the `mattermost` namespace (via the Mattermost Helm chart),
#    then run a short Tier 1 smoke test against it:
export MM_ADMIN_EMAIL="sysadmin@example.com"
export MM_ADMIN_PASSWORD="<admin-password>"

./k8s/k8s-lt-runner.sh \
  --kubeconfig "${HOME}/.kube/config" \
  --context "kind-lt-selftest" \
  --tier tier1 \
  --duration 300 \
  --site-url "http://mattermost.mattermost.svc.cluster.local:8065" \
  --image-repo mattermost/mattermost-load-test-ng \
  --image-tag k8s-latest
```

To validate manifests offline without a cluster:

```bash
./k8s/k8s-lt-runner.sh --dry-run --tier tier1 --site-url "http://mattermost.mattermost.svc.cluster.local:8065"
```

## Generating Reports (No Terraform Needed)

Capture `START_UTC` and `END_UTC` from the `lt-coordinator` Job logs, extract `deployer-report-k8s.json` from the ConfigMap, and run:

```bash
kubectl -n mattermost-loadtest get configmap loadtest-loadtest-harness-config \
  -o jsonpath='{.data.deployer-report-k8s\.json}' > /tmp/deployer-report-k8s.json

ltctl report generate \
  --config /tmp/deployer-report-k8s.json \
  --prometheus-url http://localhost:9090 \
  --label "tier1-baseline" \
  --output reports/tier1-baseline.json \
  "$START_UTC" "$END_UTC"
```

## Optional Cluster Scaffolds

If you do not already have a Kubernetes cluster, see the separate optional scaffolds:

- [`scaffold/k3s-ec2/README.md`](../scaffold/k3s-ec2/README.md) — bootstrap k3s on two EC2 instances over SSH and export a kubeconfig for this harness.
- [`scaffold/eks/README.md`](../scaffold/eks/README.md) — prerequisites for using an EKS cluster with `eksctl` or Terraform.
