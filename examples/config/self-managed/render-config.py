#!/usr/bin/env python3
"""Render config/config.json and config/coordinator.json for the self-managed
profile from a small vars file, instead of hand-editing JSON in two places.

Usage:
    python3 render-config.py path/to/vars.env [output-dir]

output-dir defaults to <repo-root>/config (i.e. this repo's real config
directory, which is gitignored and is where ltagent/ltapi/ltcoordinator look
for config.json/coordinator.json by default).

MM_TEST_MODE=unbounded uses coordinator.unbounded.json (Alert: true on every
query) as the base instead of coordinator.bounded.json (Alert: false); both
ship with the same generic Threshold values, which you may want to tune by
hand in whichever file matches your chosen mode.
"""
import json
import os
import sys
from pathlib import Path

REQUIRED_VARS = [
    "MM_SERVER_URL",
    "MM_WEBSOCKET_URL",
    "MM_ADMIN_EMAIL",
    "MM_ADMIN_PASSWORD",
    "MM_MAX_ACTIVE_USERS",
]


def parse_vars(path: Path) -> dict:
    values = {}
    for lineno, raw in enumerate(path.read_text().splitlines(), start=1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if "=" not in line:
            print(f"warning: {path}:{lineno}: ignoring line with no '=': {raw!r}", file=sys.stderr)
            continue
        key, _, value = line.partition("=")
        values[key.strip()] = value.strip()
    return values


def main() -> int:
    if len(sys.argv) < 2:
        print(__doc__, file=sys.stderr)
        return 1

    vars_path = Path(sys.argv[1])
    if not vars_path.is_file():
        print(f"error: vars file not found: {vars_path}", file=sys.stderr)
        print("Copy vars.env.sample to vars.env and fill it in first.", file=sys.stderr)
        return 1

    profile_dir = Path(__file__).resolve().parent
    repo_root = profile_dir.parent.parent.parent
    out_dir = Path(sys.argv[2]) if len(sys.argv) > 2 else repo_root / "config"

    values = parse_vars(vars_path)

    missing = [v for v in REQUIRED_VARS if not values.get(v)]
    if missing:
        print(f"error: missing/empty required value(s) in {vars_path}: {', '.join(missing)}", file=sys.stderr)
        return 1

    try:
        max_active_users = int(values["MM_MAX_ACTIVE_USERS"])
    except ValueError:
        print(f"error: MM_MAX_ACTIVE_USERS must be a whole number, got {values['MM_MAX_ACTIVE_USERS']!r}", file=sys.stderr)
        return 1
    if max_active_users <= 0:
        print(f"error: MM_MAX_ACTIVE_USERS must be greater than 0, got {max_active_users}", file=sys.stderr)
        return 1

    prometheus_url = values.get("MM_PROMETHEUS_URL", "").strip()

    test_mode = (values.get("MM_TEST_MODE") or "bounded").strip().lower()
    if test_mode not in ("bounded", "unbounded"):
        print(f"error: MM_TEST_MODE must be 'bounded' or 'unbounded', got {test_mode!r}", file=sys.stderr)
        return 1
    if test_mode == "unbounded" and not prometheus_url:
        print("error: MM_TEST_MODE=unbounded requires MM_PROMETHEUS_URL — the coordinator "
              "reads its health queries from Prometheus live to decide when to back off.", file=sys.stderr)
        return 1

    config = json.loads((profile_dir / "config.json").read_text())
    config["ConnectionConfiguration"]["ServerURL"] = values["MM_SERVER_URL"]
    config["ConnectionConfiguration"]["WebSocketURL"] = values["MM_WEBSOCKET_URL"]
    config["ConnectionConfiguration"]["AdminEmail"] = values["MM_ADMIN_EMAIL"]
    config["ConnectionConfiguration"]["AdminPassword"] = values["MM_ADMIN_PASSWORD"]
    config["UsersConfiguration"]["MaxActiveUsers"] = max_active_users

    coordinator_src = "coordinator.bounded.json" if test_mode == "bounded" else "coordinator.unbounded.json"
    coordinator = json.loads((profile_dir / coordinator_src).read_text())
    coordinator["ClusterConfig"]["MaxActiveUsers"] = max_active_users
    if prometheus_url:
        coordinator["MonitorConfig"]["PrometheusURL"] = prometheus_url

    out_dir.mkdir(parents=True, exist_ok=True)

    config_path = out_dir / "config.json"
    # config.json holds AdminPassword in plaintext; restrict it to the owner before
    # writing, since a pre-existing file's permissions survive write_text() as-is and
    # the umask alone isn't guaranteed to be restrictive.
    config_path.touch(mode=0o600, exist_ok=True)
    os.chmod(config_path, 0o600)
    config_path.write_text(json.dumps(config, indent=2) + "\n")

    (out_dir / "coordinator.json").write_text(json.dumps(coordinator, indent=2) + "\n")

    print(f"Wrote {config_path}")
    print(f"Wrote {out_dir / 'coordinator.json'} (from {coordinator_src}, {test_mode} test)")
    if not prometheus_url:
        print("Note: MM_PROMETHEUS_URL is blank — kept coordinator.json's existing PrometheusURL as-is.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
