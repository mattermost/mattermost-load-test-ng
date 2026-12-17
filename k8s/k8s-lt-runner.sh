#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHART_DIR="${SCRIPT_DIR}/charts/loadtest-harness"

KUBECONFIG_PATH="${KUBECONFIG:-}"
KUBE_CONTEXT=""
NAMESPACE="mattermost-loadtest"
RELEASE_NAME="loadtest"
TIER="tier1"
SITE_URL=""
DB_DSN="${MM_DB_DSN:-}"
PROMETHEUS_URL="http://prometheus-operated.monitoring.svc.cluster.local:9090"
MM_NAMESPACE="mattermost"
IMAGE_REPO=""
IMAGE_TAG=""
IMAGE_REGISTRY=""
ENABLE_SEED="false"
ENABLE_SERVICEMONITOR="false"
DURATION_SECONDS=""
SECRET_NAME="mattermost-loadtest-credentials"
DRY_RUN="false"

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]

Cluster-agnostic Kubernetes load-test runner for mattermost-load-test-ng (Tiers 1 and 2).
Installs only load-test workloads (ltapi StatefulSet, coordinator Job, optional ServiceMonitor)
into a dedicated namespace. Does not provision infrastructure or deploy Mattermost.

Required options:
  --site-url URL            Reachable Mattermost HTTP(S) URL (e.g. http://mattermost.mattermost.svc.cluster.local:8065)

Environment variables for credentials (never committed; stored in a K8s Secret):
  MM_ADMIN_EMAIL            Mattermost sysadmin email (required unless Secret already exists)
  MM_ADMIN_PASSWORD         Mattermost sysadmin password (required unless Secret already exists)
  MM_DB_DSN                 PostgreSQL DSN (optional, or pass --db-dsn)

Options:
  --kubeconfig PATH         Path to kubeconfig file (default: \$KUBECONFIG)
  --context NAME            Kubeconfig context to use
  --namespace NAME          Namespace to create/use (default: ${NAMESPACE})
  --release NAME            Helm release name (default: ${RELEASE_NAME})
  --tier tier1|tier2        Scale tier: tier1 (500 active) or tier2 (2,000 active) (default: ${TIER})
  --db-dsn DSN              Database DSN stored in K8s Secret (overrides MM_DB_DSN)
  --prometheus-url URL      In-cluster Prometheus URL (default: ${PROMETHEUS_URL})
  --mm-namespace NAME       Namespace where Mattermost pods run (default: ${MM_NAMESPACE})
  --image-registry REG      Optional private/airgap registry prefix
  --image-repo REPO         Container image repository override
  --image-tag TAG           Container image tag override
  --duration SECONDS        Override coordinator run duration in seconds
  --seed                    Enable the ltagent init seeding Job
  --service-monitor         Create a Prometheus Operator ServiceMonitor
  --dry-run                 Render manifests via helm template and exit
  -h, --help                Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --kubeconfig) KUBECONFIG_PATH="$2"; shift 2 ;;
    --context) KUBE_CONTEXT="$2"; shift 2 ;;
    --namespace) NAMESPACE="$2"; shift 2 ;;
    --release) RELEASE_NAME="$2"; shift 2 ;;
    --tier) TIER="$2"; shift 2 ;;
    --site-url) SITE_URL="$2"; shift 2 ;;
    --db-dsn) DB_DSN="$2"; shift 2 ;;
    --prometheus-url) PROMETHEUS_URL="$2"; shift 2 ;;
    --mm-namespace) MM_NAMESPACE="$2"; shift 2 ;;
    --image-registry) IMAGE_REGISTRY="$2"; shift 2 ;;
    --image-repo) IMAGE_REPO="$2"; shift 2 ;;
    --image-tag) IMAGE_TAG="$2"; shift 2 ;;
    --duration) DURATION_SECONDS="$2"; shift 2 ;;
    --seed) ENABLE_SEED="true"; shift ;;
    --service-monitor) ENABLE_SERVICEMONITOR="true"; shift ;;
    --dry-run) DRY_RUN="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

if [[ -z "${SITE_URL}" ]]; then
  echo "Error: --site-url is required." >&2
  usage
  exit 1
fi

case "${TIER}" in
  tier1|tier2) VALUES_FILE="${CHART_DIR}/values-${TIER}.yaml" ;;
  *) echo "Error: --tier must be 'tier1' or 'tier2' (got '${TIER}')." >&2; exit 1 ;;
esac

KUBECTL_ARGS=()
HELM_ARGS=()
if [[ -n "${KUBECONFIG_PATH}" ]]; then
  KUBECTL_ARGS+=(--kubeconfig "${KUBECONFIG_PATH}")
  HELM_ARGS+=(--kubeconfig "${KUBECONFIG_PATH}")
fi
if [[ -n "${KUBE_CONTEXT}" ]]; then
  KUBECTL_ARGS+=(--context "${KUBE_CONTEXT}")
  HELM_ARGS+=(--kube-context "${KUBE_CONTEXT}")
fi

HELM_SET_ARGS=(
  --set "target.siteURL=${SITE_URL}"
  --set "target.mattermostNamespace=${MM_NAMESPACE}"
  --set "coordinator.prometheusURL=${PROMETHEUS_URL}"
  --set "credentials.existingSecret=${SECRET_NAME}"
  --set "seed.enabled=${ENABLE_SEED}"
  --set "monitoring.serviceMonitor.enabled=${ENABLE_SERVICEMONITOR}"
)

[[ -n "${IMAGE_REGISTRY}" ]] && HELM_SET_ARGS+=(--set "global.imageRegistry=${IMAGE_REGISTRY}")
[[ -n "${IMAGE_REPO}" ]] && HELM_SET_ARGS+=(--set "image.repository=${IMAGE_REPO}")
[[ -n "${IMAGE_TAG}" ]] && HELM_SET_ARGS+=(--set "image.tag=${IMAGE_TAG}")
[[ -n "${DURATION_SECONDS}" ]] && HELM_SET_ARGS+=(--set "coordinator.durationSeconds=${DURATION_SECONDS}")

if [[ "${DRY_RUN}" == "true" ]]; then
  helm template "${RELEASE_NAME}" "${CHART_DIR}" \
    --namespace "${NAMESPACE}" \
    -f "${VALUES_FILE}" \
    "${HELM_SET_ARGS[@]}"
  exit 0
fi

command -v kubectl >/dev/null || { echo "Error: kubectl not found in PATH" >&2; exit 1; }
command -v helm >/dev/null || { echo "Error: helm not found in PATH" >&2; exit 1; }

# 1. Create namespace (idempotent)
kubectl "${KUBECTL_ARGS[@]}" create namespace "${NAMESPACE}" --dry-run=client -o yaml \
  | kubectl "${KUBECTL_ARGS[@]}" apply -f -

# 2. Upsert credentials Secret from environment variables / --db-dsn (never printed)
if [[ -n "${MM_ADMIN_EMAIL:-}" && -n "${MM_ADMIN_PASSWORD:-}" ]]; then
  SECRET_ARGS=(
    --from-literal="admin-email=${MM_ADMIN_EMAIL}"
    --from-literal="admin-password=${MM_ADMIN_PASSWORD}"
  )
  if [[ -n "${DB_DSN}" ]]; then
    SECRET_ARGS+=(--from-literal="db-dsn=${DB_DSN}")
  fi
  kubectl "${KUBECTL_ARGS[@]}" -n "${NAMESPACE}" create secret generic "${SECRET_NAME}" \
    "${SECRET_ARGS[@]}" --dry-run=client -o yaml \
    | kubectl "${KUBECTL_ARGS[@]}" apply -f -
else
  kubectl "${KUBECTL_ARGS[@]}" -n "${NAMESPACE}" get secret "${SECRET_NAME}" >/dev/null 2>&1 || {
    echo "Error: Secret '${SECRET_NAME}' does not exist in namespace '${NAMESPACE}' and MM_ADMIN_EMAIL/MM_ADMIN_PASSWORD are not set." >&2
    exit 1
  }
fi

# 3. Remove previous coordinator Job so Helm can recreate it cleanly
FULLNAME="${RELEASE_NAME}-loadtest-harness"
kubectl "${KUBECTL_ARGS[@]}" -n "${NAMESPACE}" delete job "${FULLNAME}-lt-coordinator" --ignore-not-found

# 4. Install or upgrade load-test harness workloads
helm "${HELM_ARGS[@]}" upgrade --install "${RELEASE_NAME}" "${CHART_DIR}" \
  --namespace "${NAMESPACE}" \
  -f "${VALUES_FILE}" \
  "${HELM_SET_ARGS[@]}"

# 5. Wait for lt-agent StatefulSet and stream coordinator Job logs
kubectl "${KUBECTL_ARGS[@]}" -n "${NAMESPACE}" rollout status "statefulset/${FULLNAME}-lt-agent" --timeout=5m
kubectl "${KUBECTL_ARGS[@]}" -n "${NAMESPACE}" wait --for=condition=ready pod -l "app.kubernetes.io/component=lt-coordinator,app.kubernetes.io/instance=${RELEASE_NAME}" --timeout=5m || true
kubectl "${KUBECTL_ARGS[@]}" -n "${NAMESPACE}" logs -f "job/${FULLNAME}-lt-coordinator"
kubectl "${KUBECTL_ARGS[@]}" -n "${NAMESPACE}" wait --for=condition=complete "job/${FULLNAME}-lt-coordinator" --timeout=2h
