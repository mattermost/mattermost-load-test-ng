#!/usr/bin/env python3
"""Check the prerequisites from docs/non_aws_loadtest.md against a rendered
config.json, instead of running the equivalent curl commands by hand.

Usage:
    python3 preflight-check.py path/to/config.json [path/to/coordinator.json]

Exits 0 if everything required passed, 1 if something did not.
"""
import json
import sys
import urllib.error
import urllib.request
from urllib.parse import urlparse

TIMEOUT = 10


def get_json(url: str):
    with urllib.request.urlopen(url, timeout=TIMEOUT) as resp:
        return resp.status, json.loads(resp.read())


def post_json(url: str, payload: dict):
    data = json.dumps(payload).encode()
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(req, timeout=TIMEOUT) as resp:
        return resp.status, json.loads(resp.read())


def check(label: str, fn, required: bool = True) -> bool:
    try:
        ok, detail = fn()
    except Exception as e:  # noqa: BLE001 - we want to report any failure, not crash
        ok, detail = False, str(e)
    status = "PASS" if ok else ("FAIL" if required else "WARN")
    print(f"[{status}] {label}" + (f" — {detail}" if detail and not ok else ""))
    return ok


def main() -> int:
    if len(sys.argv) < 2:
        print(__doc__, file=sys.stderr)
        return 1

    config = json.loads(open(sys.argv[1]).read())
    conn = config["ConnectionConfiguration"]
    server_url = conn["ServerURL"].rstrip("/")
    admin_email = conn["AdminEmail"]
    admin_password = conn["AdminPassword"]

    prometheus_url = None
    unbounded = False
    if len(sys.argv) > 2:
        coordinator = json.loads(open(sys.argv[2]).read())
        prometheus_url = coordinator.get("MonitorConfig", {}).get("PrometheusURL", "").rstrip("/") or None
        # Per docs/faq.md: the test is unbounded if any query has Alert enabled.
        # Prometheus is required for those; for a bounded test it's optional.
        unbounded = any(q.get("Alert") for q in coordinator.get("MonitorConfig", {}).get("Queries", []))

    all_ok = True

    def ping():
        status, body = get_json(f"{server_url}/api/v4/system/ping")
        return status == 200 and body.get("status") == "OK", None

    all_ok &= check(f"Mattermost reachable at {server_url}", ping)

    signup_state = {}

    def signup_settings():
        status, body = get_json(f"{server_url}/api/v4/config/client?format=old")
        signup_state.update(body)
        open_server = body.get("EnableOpenServer") == "true"
        signup_email = body.get("EnableSignUpWithEmail") == "true"
        if not (open_server and signup_email):
            return False, (
                "EnableOpenServer/EnableAccountCreation are off — simulated users won't be able to "
                "self-register. Enable both under Authentication > Signup in the System Console."
            )
        return True, None

    all_ok &= check("Open signup enabled (Open Server + Account Creation)", signup_settings)

    def admin_login():
        if not admin_password:
            return False, "AdminPassword is empty in config.json"
        status, body = post_json(
            f"{server_url}/api/v4/users/login",
            {"login_id": admin_email, "password": admin_password},
        )
        roles = body.get("roles", "")
        if "system_admin" not in roles:
            return False, f"login succeeded but {admin_email!r} is not a system_admin (roles: {roles!r})"
        return True, None

    all_ok &= check(f"Admin login works ({admin_email})", admin_login)

    # EnableMetrics isn't exposed on the client config, so this script can't ask
    # Mattermost directly whether it's on. :8067 on ServerURL's own host is the
    # documented default (same convention this repo's Terraform deployer uses in
    # deployment/terraform/metrics.go) — worth a best-effort try before falling
    # back to telling the user to check by hand, since ListenAddress can be
    # reconfigured and :8067 isn't guaranteed reachable from wherever this runs
    # (e.g. only scraped in-cluster, with the main port the only one exposed).
    default_metrics_url = f"{urlparse(server_url).scheme}://{urlparse(server_url).hostname}:8067/metrics"

    def metrics_default_port():
        with urllib.request.urlopen(default_metrics_url, timeout=TIMEOUT) as resp:
            body = resp.read().decode(errors="replace")
            return resp.status == 200 and "mattermost_" in body, None

    try:
        found, _ = metrics_default_port()
    except Exception:
        found = False

    if found:
        print(f"[PASS] Performance Monitoring /metrics reachable at {default_metrics_url} (default port)")
    else:
        print(f"[SKIP] Performance Monitoring /metrics endpoint — tried the default "
              f"({default_metrics_url}), no luck. That's only the default guess, not a failure — "
              "verify manually with `curl <metrics-url>/metrics | grep mattermost_` per the guide's "
              "Prerequisites section.")

    if prometheus_url:
        def prometheus_ready():
            with urllib.request.urlopen(f"{prometheus_url}/-/ready", timeout=TIMEOUT) as resp:
                return resp.status == 200, None

        prometheus_ok = check(
            f"Prometheus reachable at {prometheus_url}", prometheus_ready, required=unbounded
        )
        if unbounded:
            # The coordinator needs these queries to actually gate the run.
            all_ok &= prometheus_ok
        elif not prometheus_ok:
            print("        (not required: every query has \"Alert\": false, so this is a bounded test and "
                  "doesn't need Prometheus to run — see docs/non_aws_loadtest.md#11-bounded-vs-unbounded-choosing-your-test-mode)")
    elif unbounded:
        print("[FAIL] Prometheus reachability — PrometheusURL is empty, but this is an unbounded "
              "test (a query has \"Alert\": true) — the coordinator needs it to gate the run.")
        all_ok = False
    else:
        print("[SKIP] Prometheus reachability — no coordinator.json passed or PrometheusURL is empty.")

    print()
    if all_ok:
        print("All required checks passed.")
        return 0
    print("One or more required checks failed — see FAIL lines above before running a real test.")
    return 1


if __name__ == "__main__":
    sys.exit(main())
