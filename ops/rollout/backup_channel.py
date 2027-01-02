"""Sign a backup-only request. Never send credentials or deployment documents."""
import argparse
import json
from pathlib import Path
import secrets
import subprocess
import sys
import time

KEY = Path.home() / ".config/starlace/backup_ed25519"


def signed(request):
    raw = json.dumps(request, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()
    signature = subprocess.run(["ssh-keygen", "-Y", "sign", "-n", "xingzhi-backup-v1", "-f", str(KEY)],
                               input=raw, check=True, capture_output=True).stdout.decode()
    return dict(request=request, signature=signature)


def call(action, plan=None, identifier=None):
    request = dict(action=action, time=int(time.time()), nonce=secrets.token_hex(16))
    if plan is not None:
        if action != "finish":
            plan["Nonce"] = request["nonce"]
        request["plan"] = plan
    if identifier:
        request["id"] = identifier
    payload = json.dumps(signed(request), separators=(",", ":")).encode()
    if len(payload) > 65536:
        sys.exit("Plan too large")
    return json.loads(subprocess.run(["ssh", "-oBatchMode=yes", "vps",
        "/usr/bin/python3 -IB /opt/xingzhi/rollout-trio/trio_backup.py"],
        input=payload, stdout=subprocess.PIPE, check=True, timeout=600).stdout)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["status", "check", "run"])
    args = parser.parse_args()
    state = call("status")
    if args.action == "status":
        print(json.dumps(state))
        return
    if not state["ready"]:
        sys.exit("Release queue unavailable")
    plan = json.load(sys.stdin)
    plan.update(Base=state["base"], Fingerprint="")
    plan["Fingerprint"] = call("check", plan)["fingerprint"]
    if args.action == "check":
        print("Plan accepted")
        return
    identifier = call("apply", plan)["id"]
    print("Submitted", identifier, flush=True)
    for _ in range(240):
        time.sleep(10)
        state = call("status", identifier=identifier)
        if state["frozen"] or state["status"] == "failed":
            sys.exit("Release stopped. Inspect the queue before continuing.")
        if state["status"] == "applied" and state["ready"]:
            call("finish", plan)
            print("Probed and enabled", plan["Channel"])
            return
    sys.exit("Timed out. Inspect the queue before continuing.")


if __name__ == "__main__":
    main()
