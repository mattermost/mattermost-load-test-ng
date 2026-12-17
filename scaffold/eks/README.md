# Optional Scaffold: Amazon EKS Prerequisites

> **Optional.** This scaffold provisions nothing new; it documents the prerequisites for obtaining an EKS kubeconfig to pass into the core harness (`./k8s/k8s-lt-runner.sh`).

## Prerequisites

- An existing EKS cluster provisioned via `eksctl`, Terraform (`terraform-aws-modules/eks`), or your platform team.
- Recommended node layout for Tier 1 / Tier 2 runs:
  - One general node group for Mattermost + PostgreSQL / monitoring.
  - One dedicated node group (e.g., `c7i.xlarge` or `c7i.2xlarge`, labeled `workload=loadgen`) for `lt-agent` pods so load-generator CPU/network does not contend with Mattermost.
- A default `StorageClass` (e.g. `gp3` via `aws-ebs-csi-driver`) if enabling `snapshots.enabled=true`.
- `aws`, `kubectl`, and `helm` installed locally with permissions to create the `mattermost-loadtest` namespace.

## Export Kubeconfig

```bash
export AWS_REGION="us-east-1"
export EKS_CLUSTER_NAME="<your-eks-cluster-name>"
export OUT_KUBECONFIG="${HOME}/.kube/eks-loadtest.yaml"

aws eks update-kubeconfig \
  --region "${AWS_REGION}" \
  --name "${EKS_CLUSTER_NAME}" \
  --kubeconfig "${OUT_KUBECONFIG}"

kubectl --kubeconfig "${OUT_KUBECONFIG}" get nodes
```

### Example `eksctl` Cluster Creation (if starting from scratch)

```bash
eksctl create cluster \
  --name "${EKS_CLUSTER_NAME}" \
  --region "${AWS_REGION}" \
  --nodegroup-name mattermost \
  --node-type c7i.xlarge \
  --nodes 2

eksctl create nodegroup \
  --cluster "${EKS_CLUSTER_NAME}" \
  --region "${AWS_REGION}" \
  --name loadgen \
  --node-type c7i.xlarge \
  --nodes 1 \
  --node-labels workload=loadgen
```

## Hand Off to the Core Harness

Deploy Mattermost separately with the Mattermost Helm chart, then run Tier 1 or Tier 2:

```bash
./k8s/k8s-lt-runner.sh \
  --kubeconfig "${OUT_KUBECONFIG}" \
  --tier tier1 \
  --site-url "http://mattermost.mattermost.svc.cluster.local:8065"
```
