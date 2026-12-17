# Mattermost load-test-ng

Mattermost load-test-ng provides a set of tools written in [Go](https://golang.org/) to help profiling [Mattermost](https://github.com/mattermost/mattermost) under heavy load, simulating real-world usage of a server installation at scale.

It's a complete rewrite of the [previous](https://github.com/mattermost/mattermost-load-test) load-test tool which served as inspiration.

## Goals

- Give an estimate on the maximum number of concurrently active users the target system supports.
- Enable more control over the load to generate through the use of [Controllers](docs/controllers.md).
- Provide extensive documentation from lower level code details to higher level guides and walk-throughs.

## Documentation

Documentation and implementation details can be found in the [docs](docs/) folder.
Code specific documentation can be found on [GoDoc](https://godoc.org/github.com/mattermost/mattermost-load-test-ng).

## Kubernetes Load-Test Harness (Tiers 1 & 2)

A cluster-agnostic Kubernetes harness (Helm chart + runner script + multi-stage `Dockerfile.k8s`) is available under [`k8s/`](k8s/README.md) for running **Tier 1 (500 active users)** and **Tier 2 (2,000 active users)** against any conformant cluster without SSH, systemd, or AWS Terraform. The existing `ltctl` EC2 path is unchanged.

Required cluster features: ability to create a namespace, a reachable Mattermost service deployed separately, and a default `StorageClass` (when snapshot PVCs are enabled).

### Run Tier 1 on Any Conformant Cluster

```bash
docker build -f Dockerfile.k8s -t mattermost/mattermost-load-test-ng:k8s-latest .

export MM_ADMIN_EMAIL="sysadmin@example.com"
export MM_ADMIN_PASSWORD="<admin-password>"
export MM_DB_DSN="postgres://mmuser:<db-password>@postgres.mattermost.svc.cluster.local:5432/mattermost?sslmode=disable"

./k8s/k8s-lt-runner.sh \
  --kubeconfig "${KUBECONFIG}" \
  --context "$(kubectl config current-context)" \
  --tier tier1 \
  --site-url "http://mattermost.mattermost.svc.cluster.local:8065"
```

### Kind Self-Test (Tier 1)

```bash
kind create cluster --name lt-selftest
docker build -f Dockerfile.k8s -t mattermost/mattermost-load-test-ng:k8s-latest .
kind load docker-image mattermost/mattermost-load-test-ng:k8s-latest --name lt-selftest

export MM_ADMIN_EMAIL="sysadmin@example.com"
export MM_ADMIN_PASSWORD="<admin-password>"

./k8s/k8s-lt-runner.sh \
  --kubeconfig "${HOME}/.kube/config" \
  --context "kind-lt-selftest" \
  --tier tier1 \
  --duration 300 \
  --site-url "http://mattermost.mattermost.svc.cluster.local:8065"
```

See [`k8s/README.md`](k8s/README.md) for Tier 2, airgap registry overrides, and `ltctl report` usage, and [`scaffold/k3s-ec2/README.md`](scaffold/k3s-ec2/README.md) / [`scaffold/eks/README.md`](scaffold/eks/README.md) for optional cluster scaffolds.

## Help

If you need any help you can join the [Developers: Performance](https://community.mattermost.com/core/channels/developers-performance) channel and ask developers any question related to this project.
