#!/usr/bin/env bash
# One-command path through docs/non_aws_loadtest.md's sections 3-4 for the
# self-managed profile: render config from vars.env, run preflight checks,
# seed data, sanity-check, then start the test (bounded or unbounded,
# per vars.env's MM_TEST_MODE) and leave it running until you stop it.
#
# Usage: ./quickstart.sh [-y|--yes] [path/to/vars.env]
#   -y, --yes   skip the "this will create real data" confirmation prompt,
#               for scripted/repeat runs.
set -euo pipefail

ASSUME_YES=false
VARS_FILE=""
for arg in "$@"; do
  case "$arg" in
    -y|--yes) ASSUME_YES=true ;;
    *) VARS_FILE="$arg" ;;
  esac
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
VARS_FILE="${VARS_FILE:-$SCRIPT_DIR/vars.env}"

if [ ! -f "$VARS_FILE" ]; then
  echo "error: $VARS_FILE not found." >&2
  echo "Copy vars.env.sample to vars.env (next to this script) and fill it in first." >&2
  exit 1
fi

echo "==> Rendering config from $VARS_FILE"
python3 "$SCRIPT_DIR/render-config.py" "$VARS_FILE" "$REPO_ROOT/config"

MM_DIST_DIR="$(grep -E '^[[:space:]]*MM_DIST_DIR[[:space:]]*=' "$VARS_FILE" | tail -1 | cut -d= -f2- | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' || true)"
if [ -n "$MM_DIST_DIR" ]; then
  # MM_DIST_DIR is used from $REPO_ROOT below (so a relative path, e.g. the "dist"
  # default from the offline build command, means $REPO_ROOT/dist) — check it from
  # there too, not from wherever quickstart.sh itself was invoked.
  if ! ( cd "$REPO_ROOT" && [ -x "$MM_DIST_DIR/ltagent" ] && [ -x "$MM_DIST_DIR/ltapi" ] ); then
    echo "error: MM_DIST_DIR=$MM_DIST_DIR is set, but ltagent/ltapi weren't found there (or aren't executable)." >&2
    echo "A relative path is resolved against $REPO_ROOT." >&2
    echo "Build them first, on a machine with internet access:" >&2
    echo "  go build -o \"$MM_DIST_DIR\" ./cmd/ltagent ./cmd/ltapi ./cmd/ltcoordinator ./cmd/ltctl" >&2
    exit 1
  fi
  LTAGENT_CMD=("$MM_DIST_DIR/ltagent")
  LTAPI_CMD=("$MM_DIST_DIR/ltapi")
else
  LTAGENT_CMD=(go run ./cmd/ltagent)
  LTAPI_CMD=(go run ./cmd/ltapi)
fi

echo
echo "==> Running preflight checks"
python3 "$SCRIPT_DIR/preflight-check.py" "$REPO_ROOT/config/config.json" "$REPO_ROOT/config/coordinator.json"

SERVER_URL="$(python3 -c "import json; print(json.load(open('$REPO_ROOT/config/config.json'))['ConnectionConfiguration']['ServerURL'])")"
MAX_USERS="$(python3 -c "import json; print(json.load(open('$REPO_ROOT/config/config.json'))['UsersConfiguration']['MaxActiveUsers'])")"
TEST_MODE="$(python3 -c "
import json
qs = json.load(open('$REPO_ROOT/config/coordinator.json'))['MonitorConfig']['Queries']
print('unbounded' if any(q.get('Alert') for q in qs) else 'bounded')
")"

echo
echo "This will create real teams, channels, and up to $MAX_USERS test users on:"
echo "    $SERVER_URL"
echo "load-test-ng does not clean this data up afterward — see docs/non_aws_loadtest.md."
if [ "$ASSUME_YES" = false ]; then
  read -r -p "Continue? [y/N] " REPLY
  case "$REPLY" in
    [yY]|[yY][eE][sS]) ;;
    *) echo "Aborted."; exit 1 ;;
  esac
fi

echo
echo "==> Seeding initial data (ltagent init)"
( cd "$REPO_ROOT" && "${LTAGENT_CMD[@]}" init )

echo
echo "==> Sanity-check run (5 users, 20s) — see docs/non_aws_loadtest.md section 4 (Before)"
( cd "$REPO_ROOT" && "${LTAGENT_CMD[@]}" -n 5 -d 20 )

if (exec 3<>/dev/tcp/127.0.0.1/4000) 2>/dev/null; then
  exec 3<&- 3>&-
  echo "error: port 4000 (ltapi's default) is already in use by something else." >&2
  echo "Stop it first — it may be a previous quickstart.sh run that didn't exit cleanly:" >&2
  echo "  lsof -nP -iTCP:4000 -sTCP:LISTEN" >&2
  exit 1
fi

echo
echo "==> Starting ltapi"
( cd "$REPO_ROOT" && exec "${LTAPI_CMD[@]}" ) &
LTAPI_PID=$!

cleanup() {
  echo
  echo "==> Stopping coordinator and ltapi"
  curl -s -X POST "http://localhost:4000/coordinator/ltq0/stop" >/dev/null 2>&1 || true
  kill "$LTAPI_PID" 2>/dev/null || true
  wait "$LTAPI_PID" 2>/dev/null || true
  # When running online, $LTAPI_PID is `go run`'s own PID, not the compiled ltapi
  # binary it spawns as a child — killing it doesn't reliably kill that child too,
  # which can leave port 4000 held. Clean up whatever's still listening on it.
  local port_pids
  port_pids="$(lsof -nP -tiTCP:4000 -sTCP:LISTEN 2>/dev/null || true)"
  if [ -n "$port_pids" ]; then
    kill $port_pids 2>/dev/null || true
  fi
}
trap cleanup EXIT INT TERM

echo "Waiting for ltapi to come up..."
for _ in $(seq 1 15); do
  if ! kill -0 "$LTAPI_PID" 2>/dev/null; then
    echo "error: ltapi exited before becoming ready — is something else already using port 4000?" >&2
    echo "  lsof -nP -iTCP:4000 -sTCP:LISTEN" >&2
    exit 1
  fi
  # Any HTTP response (even a 404) means the server is listening; curl only
  # exits non-zero here if it couldn't connect at all.
  curl -s -o /dev/null "http://localhost:4000/" && break
  sleep 1
done

echo
echo "==> Creating and starting the $TEST_MODE coordinator run (id: ltq0)"
create_out="$(curl -s -w '\n%{http_code}' -X POST "http://localhost:4000/coordinator/create?id=ltq0" \
  -d "{\"CoordinatorConfig\": $(cat "$REPO_ROOT/config/coordinator.json"), \"LoadTestConfig\": $(cat "$REPO_ROOT/config/config.json")}")"
create_code="${create_out##*$'\n'}"
create_body="${create_out%$'\n'*}"
if [ "$create_code" -lt 200 ] || [ "$create_code" -ge 300 ]; then
  echo "error: creating the coordinator failed (HTTP $create_code): $create_body" >&2
  exit 1
fi

run_out="$(curl -s -w '\n%{http_code}' -X POST "http://localhost:4000/coordinator/ltq0/run")"
run_code="${run_out##*$'\n'}"
run_body="${run_out%$'\n'*}"
if [ "$run_code" -lt 200 ] || [ "$run_code" -ge 300 ]; then
  echo "error: starting the coordinator failed (HTTP $run_code): $run_body" >&2
  exit 1
fi
echo "$run_body"
echo
echo "==> Test running ($TEST_MODE). Tailing ltcoordinator.log (Ctrl-C to stop the test and exit)."
tail -n 0 -f "$REPO_ROOT/ltcoordinator.log" &
TAIL_PID=$!
trap 'kill "$TAIL_PID" 2>/dev/null || true; cleanup' EXIT INT TERM
wait "$LTAPI_PID"
