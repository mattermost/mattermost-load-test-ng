#!/usr/bin/env bash
# Regenerates loadtest/store/testdata/webapp_action_types.txt from the webapp
# action type definitions. Usage: scripts/gen_webapp_action_types.sh [WEBAPP_SRC]
# WEBAPP_SRC defaults to $MM_WEBAPP_SRC or the local mattermost checkout's webapp/channels/src.
set -euo pipefail

SRC="${1:-${MM_WEBAPP_SRC:-$HOME/projects/mm/mattermost/webapp/channels/src}}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/loadtest/store/testdata/webapp_action_types.txt"

DIRS=()
for d in "$SRC/packages/mattermost-redux/src/action_types" "$SRC/action_types"; do
	[ -d "$d" ] && DIRS+=("$d")
done
if [ ${#DIRS[@]} -eq 0 ]; then
	echo "no action_types directory found under $SRC" >&2
	exit 1
fi

grep -ohE '^\s+[A-Z0-9_]+:' "${DIRS[@]/%//}"*.ts | tr -d ' \t:' | LC_ALL=C sort -u >"$OUT"
echo "wrote $(wc -l <"$OUT") action types to $OUT"
