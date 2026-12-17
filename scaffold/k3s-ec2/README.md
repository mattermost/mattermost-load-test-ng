# Optional Scaffold: k3s on Two EC2 Instances

> **Optional.** The core Kubernetes harness in `k8s/` works with any conformant kubeconfig. All SSH usage is isolated to this scaffold directory; the core harness uses zero SSH or systemd.

This scaffold documents how to bootstrap a lightweight two-node k3s cluster on EC2 (one server node for Mattermost, one agent node tainted/labeled for `load-test-ng`) and write a local kubeconfig for `./k8s/k8s-lt-runner.sh`.

## Prerequisites

- Two Ubuntu/RHEL EC2 instances in the same VPC with security group rules allowing:
  - SSH (`22/tcp`) from your workstation
  - Kubernetes API (`6443/tcp`) from your workstation and between nodes
  - Flannel VXLAN (`8472/udp`) and kubelet (`10250/tcp`) between nodes
- SSH key path in `SSH_KEY` (never commit keys or kubeconfigs).

## Bootstrap Steps

```bash
export SERVER_IP="<ec2-server-public-or-private-ip>"
export AGENT_IP="<ec2-agent-public-or-private-ip>"
export SSH_USER="ubuntu"
export SSH_KEY="${HOME}/.ssh/id_ed25519"
export OUT_KUBECONFIG="${HOME}/.kube/k3s-loadtest.yaml"

# 1. Install k3s server on node 1
ssh -i "${SSH_KEY}" "${SSH_USER}@${SERVER_IP}" \
  "curl -sfL https://get.k3s.io | INSTALL_K3S_EXEC='--tls-san ${SERVER_IP}' sh -"

# 2. Fetch the node join token
K3S_TOKEN="$(ssh -i "${SSH_KEY}" "${SSH_USER}@${SERVER_IP}" 'sudo cat /var/lib/rancher/k3s/server/node-token')"

# 3. Join node 2 as the load-generator agent node
ssh -i "${SSH_KEY}" "${SSH_USER}@${AGENT_IP}" \
  "curl -sfL https://get.k3s.io | K3S_URL='https://${SERVER_IP}:6443' K3S_TOKEN='${K3S_TOKEN}' sh -"

# 4. Copy kubeconfig locally and rewrite loopback address to SERVER_IP
ssh -i "${SSH_KEY}" "${SSH_USER}@${SERVER_IP}" 'sudo cat /etc/rancher/k3s/k3s.yaml' \
  | sed "s/127.0.0.1/${SERVER_IP}/g" > "${OUT_KUBECONFIG}"
chmod 600 "${OUT_KUBECONFIG}"

# 5. Verify both nodes are Ready
kubectl --kubeconfig "${OUT_KUBECONFIG}" get nodes
```

## Hand Off to the Core Harness

Deploy Mattermost separately with the Mattermost Helm chart using `--kubeconfig "${OUT_KUBECONFIG}"`, then run Tier 1 or Tier 2 with the core harness:

```bash
./k8s/k8s-lt-runner.sh \
  --kubeconfig "${OUT_KUBECONFIG}" \
  --tier tier1 \
  --site-url "http://mattermost.mattermost.svc.cluster.local:8065"
```
