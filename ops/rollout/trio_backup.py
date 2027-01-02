"""Coordinator-only, signed add-only backup channel operations."""
from contextlib import redirect_stdout
import hashlib
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import require
from traffic import LocalSocket
from trio_manifest import ROOT, HOSTS, key, target, trusted
from trio_catalog import encode, load
import trio_stage as stage
from trio_stage import OLD

NAMESPACE = "xingzhi-backup-v1"
SIGNERS = ROOT / "backup-signer"
EVENTS = ROOT / "backup-events"
HEX = re.compile("[a-f0-9]{64}")
PATHS = {"gemini", "/v1/chat/completions", "/v1/messages", "/v1/responses"}


def verify(envelope, fresh=True):
    request = envelope["request"]
    with tempfile.NamedTemporaryFile() as sig:
        sig.write(envelope["signature"].encode("ascii"))
        sig.flush()
        subprocess.run(["ssh-keygen", "-Y", "verify", "-f", str(trusted(SIGNERS)),
                        "-I", "backup-channel", "-n", NAMESPACE, "-s", sig.name],
                       input=encode(request), capture_output=True, check=True, timeout=5)
    require(re.fullmatch("[a-f0-9]{32}", request["nonce"]) and
            (not fresh or abs(time.time() - request["time"]) <= 60), "expired")
    return request


def record(name, data):
    EVENTS.mkdir(mode=0o700, exist_ok=True)
    with (trusted(EVENTS, directory=True) / name).open("xb") as out:
        os.fchmod(out.fileno(), 0o600)
        out.write(encode(data))
        out.flush()
        os.fsync(out.fileno())
    stage.sync_dir(EVENTS)


def append_backup(public, plan):
    require(set(plan) == {"Channel", "Name", "Origin", "Group", "External", "Unit", "Pool",
                          "Models", "Base", "Fingerprint", "Nonce"}, "unexpected fields")
    channel = plan["Channel"]
    require(type(channel) is int and channel > 0 and type(plan["Unit"]) in (int, float)
            and math.isfinite(plan["Unit"]) and plan["Unit"] > 0
            and isinstance(plan["External"], str) and 1 <= len(plan["Models"]) <= 8
            and all(isinstance(plan[k], str) and plan[k].strip() for k in ("Name", "Origin", "Group", "Pool")),
            "invalid channel")
    files = public["files"]
    rules, prices, routes = (json.loads(files[n + ".json"]) for n in ("procurement", "purchase", "routes"))
    require(str(channel) not in rules and not any(k.startswith(f"{channel}/") for k in prices)
            and not any(str(r["Channel"]) == str(channel) for group in routes.values()
                        for rows in group.get("Models", {}).values() for r in rows), "already configured")
    rules[str(channel)] = dict(name=plan["Name"], origin=plan["Origin"], group=plan["Group"],
                               group_id=plan["External"], unit=plan["Unit"])
    for model, spec in plan["Models"].items():
        require(set(spec) == {"Template", "Target", "Price", "Paths"} and model and "/" not in model
                and type(spec["Template"]) is int and type(spec["Target"]) is int
                and isinstance(spec["Price"], str) and 0 < len(spec["Price"]) <= 4096, "invalid model")
        rows = routes[plan["Pool"]]["Models"][model]
        copies = [dict(r, Channel=channel) for r in rows if r["Channel"] == spec["Template"]]
        paths = sorted({r["Path"] for r in copies})
        require(paths and set(paths) <= PATHS and all(set(r) <= {"Channel", "Path", "TextOnly",
                "NoTools", "ChatAdapter"} for r in copies) and len(paths) == len(copies), "unsafe route")
        require(spec["Paths"] == paths, "route mismatch")
        rows.extend(copies)
        prices[f"{channel}/{model}"] = spec["Price"]
    for name, value in (("procurement", rules), ("purchase", prices), ("routes", routes)):
        files[name + ".json"] = encode(value).decode()


def authorize_command(row, raw):
    require(HEX.fullmatch(row["id"]) and hashlib.sha256(raw).hexdigest() == row["id"], "wrong command")
    request = verify(json.loads(trusted(EVENTS / row["id"]).read_bytes()), fresh=False)
    plan = request["plan"]
    require(request["action"] == "apply" and request["nonce"] == plan["Nonce"] and encode(plan) == raw
            and plan["Base"] == row["base"] and row["actor"] == 1
            and row["field"] == f"backup.{plan['Channel']}", "wrong scope")
    return plan


def web(live, action, plan):
    item = target(live, OLD)
    pid = stage.identity(OLD, item)["State"]["Pid"]
    require(pid > 1 and stage.check(OLD, item), "inactive generation")
    conn = LocalSocket(f"/proc/{pid}/root/run/generation/admission.sock")
    conn.timeout = 480
    try:
        conn.request("POST", "/backup-channel", encode(dict(Action=action, Payload=encode(plan).decode())))
        response = conn.getresponse()
        result = response.read(65).decode()
        require(response.status == 200 and HEX.fullmatch(result), "web rejected operation")
        return result
    finally:
        conn.close()


def execute(envelope):
    import trio_jobs
    from trio_release import Controller, Fleet
    request = verify(envelope)
    action = request["action"]
    ctl = Controller(ROOT, Fleet(), trio_jobs)
    with ctl.journal.lock():
        state = ctl.state = ctl.journal.read()
        live = state["live"]
        pin = live["catalog_sha256"]
        ready = state["rollback_verified"] == key(live) and not any(state.get(k) for k in (
            "trial", "pending", "running", "retired", "behind", "offline", "frozen", "interrupted", "auto_aux"))
        if action == "status":
            result = dict(base=pin, ready=ready, frozen=bool(state["frozen"]))
            identifier = request.get("id")
            if ready and not identifier:
                require(web(live, "status", dict(Base=pin)) == pin, "socket generation mismatch")
            if identifier:
                require(HEX.fullmatch(identifier), "invalid command")
                result["status"] = trio_jobs.query("new_api", "SELECT status FROM starlace_config.commands "
                    f"WHERE id='{identifier}' AND field LIKE 'backup.%'") or "waiting"
            return result
        require(ready and action in ("apply", "check", "finish"), "unavailable")
        plan = request["plan"]
        raw = encode(plan)
        identifier = hashlib.sha256(raw).hexdigest()
        if action != "finish":
            require(plan["Base"] == pin and plan["Nonce"] == request["nonce"], "stale plan")
            public, _ = load(pin)
            append_backup(public, plan)
        if action == "check":
            return dict(fingerprint=web(live, action, plan))
        with ctl.fleet.locks(HOSTS) as nodes:
            ctl.verify(live, nodes)
            require(abs(time.time() - request["time"]) <= 60, "expired")
            if action == "apply":
                record(identifier, envelope)
            else:
                authorize_command(dict(id=identifier, base=plan["Base"], actor=1,
                                       field=f"backup.{plan['Channel']}"), raw)
                require(pin != plan["Base"], "not deployed")
                record(identifier + ".finish", dict(time=request["time"]))
            require(web(live, action, plan) == identifier, "command mismatch")
            if action == "finish":
                record(identifier + ".enabled", dict(time=int(time.time()), pin=pin))
            return dict(id=identifier, action=action)


if __name__ == "__main__":
    os.umask(0o077)
    try:
        require(__debug__ and os.geteuid() == 0 and trusted(ROOT / "host").read_text().strip() == OLD,
                "coordinator required")
        with redirect_stdout(None):
            result = execute(json.loads(sys.stdin.buffer.read(65537)))
        print(json.dumps(result))
    except Exception as exc:
        sys.exit("backup operation rejected: " + type(exc).__name__)
