#!/usr/bin/env bash
# One-command path through docs/non_aws_loadtest.md's Steps 2-5 for the
# local-k8s profile: render config from vars.env, run preflight checks,
# seed data, sanity-check, then start a bounded test and leave it running
# until you stop it.
#
# Usage: ./quickstart.sh [path/to/vars.env]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
VARS_FILE="${1:-$SCRIPT_DIR/vars.env}"

if [ ! -f "$VARS_FILE" ]; then
  echo "error: $VARS_FILE not found." >&2
  echo "Copy vars.env.sample to vars.env (next to this script) and fill it in first." >&2
  exit 1
fi

echo "==> Rendering config from $VARS_FILE"
python3 "$SCRIPT_DIR/render-config.py" "$VARS_FILE" "$REPO_ROOT/config"

echo
echo "==> Running preflight checks"
python3 "$SCRIPT_DIR/preflight-check.py" "$REPO_ROOT/config/config.json" "$REPO_ROOT/config/coordinator.json"

echo
echo "==> Seeding initial data (ltagent init)"
( cd "$REPO_ROOT" && go run ./cmd/ltagent init )

echo
echo "==> Sanity-check run (5 users, 20s) — see docs/non_aws_loadtest.md Step 4"
( cd "$REPO_ROOT" && go run ./cmd/ltagent -n 5 -d 20 )

echo
echo "==> Starting ltapi"
( cd "$REPO_ROOT" && exec go run ./cmd/ltapi ) &
LTAPI_PID=$!

cleanup() {
  echo
  echo "==> Stopping coordinator and ltapi"
  curl -s -X POST "http://localhost:4000/coordinator/ltq0/stop" >/dev/null 2>&1 || true
  kill "$LTAPI_PID" 2>/dev/null || true
  wait "$LTAPI_PID" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

echo "Waiting for ltapi to come up..."
for _ in $(seq 1 15); do
  # Any HTTP response (even a 404) means the server is listening; curl only
  # exits non-zero here if it couldn't connect at all.
  curl -s -o /dev/null "http://localhost:4000/" && break
  sleep 1
done

echo
echo "==> Creating and starting the bounded coordinator run (id: ltq0)"
curl -s -X POST "http://localhost:4000/coordinator/create?id=ltq0" \
  -d "{\"CoordinatorConfig\": $(cat "$REPO_ROOT/config/coordinator.json"), \"LoadTestConfig\": $(cat "$REPO_ROOT/config/config.json")}" >/dev/null
curl -s -X POST "http://localhost:4000/coordinator/ltq0/run"
echo
echo
echo "==> Bounded test running. Tailing ltcoordinator.log (Ctrl-C to stop the test and exit)."
tail -n 0 -f "$REPO_ROOT/ltcoordinator.log" &
TAIL_PID=$!
trap 'kill "$TAIL_PID" 2>/dev/null || true; cleanup' EXIT INT TERM
wait "$LTAPI_PID"
