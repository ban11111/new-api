"""Run scheduled reads only on the approved, serving old VPS generation."""
import fcntl
import json
import os
from pathlib import Path
import sys

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import require
from traffic import LocalSocket, control
from trio_manifest import ROOT, ROUTERS, approved, key, target, trusted
from trio_stage import OLD, check, env_of, identity


def main():
    require(__debug__ and os.geteuid() == 0 and trusted(ROOT / "host").read_text().strip() == OLD,
            "wrong scheduler host")
    state = json.loads(trusted(ROOT / "journal.json").read_bytes())
    if state["running"]:
        print("Release in progress, retry on next timer")
        return
    live = state["live"]
    require(approved(key(live)) == live, "unapproved generation")
    item = target(live, OLD)
    route = control(ROUTERS[OLD])
    require(not route["withdrawn"] and route["active"] == item["port"], "inactive upstream scheduler")
    info = identity(OLD, item)
    pid = info["State"]["Pid"]
    require(pid > 1 and check(OLD, item), "unverified scheduler")
    root = Path(f"/proc/{pid}/root")
    ledger = Path(env_of(info)["TEXT_BILLING_SHADOW_DIR"])
    history = root / ledger.relative_to("/") / "upstream-history.json"
    require(history.is_file() and not history.is_symlink() and json.loads(history.read_bytes()),
            "missing upstream history")
    conn = LocalSocket(f"/proc/{pid}/root/run/generation/admission.sock")
    conn.timeout = 300
    try:
        conn.connect()
        route = control(ROUTERS[OLD])
        require(not route["withdrawn"] and route["active"] == item["port"]
                and identity(OLD, item)["State"]["Pid"] == pid, "scheduler changed")
        conn.request("POST", "/upstream")
        require(conn.getresponse().status == 204, "upstream schedule failed")
        print("Schedule checked", item["version"], item["port"])
    finally:
        conn.close()


if __name__ == "__main__":
    with open("/opt/xingzhi/.codex-gateway.lock", "rb") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("Gateway maintenance in progress, retry on next timer")
        else:
            main()
