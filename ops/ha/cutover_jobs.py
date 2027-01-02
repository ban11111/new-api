"""Locked inspection and graceful shutdown of the original background owners."""
from contextlib import ExitStack
import hashlib
import json
from pathlib import Path
import socket
import time
import subprocess

from controller import require
from trio_manifest import MAIN, ROOT, approved, trusted
import trio_catalog as catalog
import trio_jobs as jobs
import trio_pair as pair
import trio_stage as stage
import trio_worker as worker

CHECKOUT = Path("/opt/arcbridge-fde-ha-81e8fdbf/checkout")
FDE = "arcbridge-ha-81e8fdbf-checkout"
STOP = "881ac5dbf115ec397e5c435260c77f362a7fbf42b3f6a65307c4805d9b02857b"


def candidate(name, session, live):
    receipt, cfg, build = pair.recorded(name, session, live)
    require(stage.run("findmnt", "-no", "FSTYPE", "/run") == "tmpfs", "volatile mount required")
    with ExitStack() as stack:
        for directory in (worker.SOCKET, worker.LOCAL):
            directory.mkdir(mode=0o700)
            stack.callback(directory.rmdir)
        # Recreate the exact mount contract without any listener or database.
        sock = stack.enter_context(socket.socket(socket.AF_UNIX))
        path = worker.SOCKET / ".s.PGSQL.15432"
        sock.bind(str(path))
        stack.callback(path.unlink)
        path.chmod(0o600)
        private = worker.LOCAL / (build["catalog_sha256"] + ".json")
        stack.callback(private.unlink, missing_ok=True)
        worker.binding(name, build)
        pair.inactive(cfg, build)
        ids = stage.docker("ps", "-aq", "--no-trunc").split()
        fmt = "{{json .NetworkSettings.Networks.xingzhi_default}}"
        rows = stage.docker("inspect", "-f", fmt, *ids).splitlines()
        require(len(rows) == len(ids) and cfg["id"] in ids, "missing candidate network")
        for cid, line in zip(ids, rows):
            endpoint = json.loads(line)
            if endpoint and cid != cfg["id"]:
                require(cfg["ip"] not in (endpoint.get("IPAddress"),
                                          (endpoint.get("IPAMConfig") or {}).get("IPv4Address")),
                        "candidate address occupied")
    return hashlib.sha256(json.dumps(receipt, sort_keys=True).encode()).hexdigest()


def identity(d):
    state = d["State"]
    require(state["Status"] == "running" and state["Running"] and state["Pid"] > 1
            and d["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped", "unexpected owner")
    return dict(id=d["Id"], pid=state["Pid"], started=state["StartedAt"], image=d["Image"])


def checkout():
    script = CHECKOUT / "stop-for-release.sh"
    require(script.resolve() == script and script.stat().st_uid == 0 and not script.stat().st_mode & 0o022
            and stage.checksum(script) == STOP, "checkout shutdown script changed")
    d = stage.inspect(FDE)
    live_checkout()
    require(d["Config"]["Labels"]["win.arcbridgefde.shutdown"] == "graceful-v1"
            and d["Config"]["StopSignal"] == "SIGTERM"
            and stage.docker("compose", "--project-directory", str(CHECKOUT), "ps", "-q", "checkout")
            == d["Id"], "unexpected checkout owner")
    return identity(d)


def owners(name, live):
    result = {}
    if name in MAIN:
        result["checkout"] = checkout()
    if name == jobs.OLD:
        require(jobs.verify(approved(live)), "old owner unavailable")
        (job,), (reader,) = jobs.inventory()
        result.update(worker=identity(job), reader=identity(reader))
    else:
        require(not any(jobs.inventory()), "other owner present")
    return result


def stop(role, proof):
    cid = proof["id"]
    require(identity(stage.inspect(cid)) == proof, "owner changed")
    if role == "checkout":
        require(checkout() == proof, "checkout changed")
    stage.docker("update", "--restart=no", cid)
    d = stage.inspect(cid)
    require(d["State"]["Pid"] == proof["pid"] and d["State"]["StartedAt"] == proof["started"]
            and d["HostConfig"]["RestartPolicy"]["Name"] == "no", "shutdown barrier changed")
    if role == "checkout":
        subprocess.run(["./stop-for-release.sh"], cwd=CHECKOUT, check=True, stdin=subprocess.DEVNULL,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    else:
        stage.docker("stop", "--timeout=-1", cid, timeout=None)
    jobs.stopped(cid)


def drain(name, live, session, original, digest):
    require(owners(name, live) == original, "job identity changed")
    if name in MAIN:
        require(candidate(name, session, live) == digest, "candidate pair changed")
    catalog.persist(ROOT / "maintenance-jobs.json", json.dumps(dict(session=session, live=live,
                    node=name, owners=original, pair=digest), sort_keys=True).encode())
    if name in MAIN:
        stop("checkout", original["checkout"])
    if name == jobs.OLD:
        require(jobs.verify(approved(live)) and candidate(name, session, live) == digest,
                "worker recheck failed")
        stop("reader", original["reader"])
        stop("worker", original["worker"])
        jobs.postgres(False)
        require(jobs.query("postgres", jobs.READER_SQL) == "t|t|t|0|0", "reader lock remains")
    require(not any(jobs.inventory()), "jobs still active")
    return True


def start_previous(role, proof, live):
    cid = proof["id"]
    d = jobs.stopped(cid)
    require(d["Image"] == proof["image"] and d["State"]["StartedAt"] == proof["started"],
            "previous owner changed")
    if role != "checkout":
        item = approved(live)
        build = jobs.releases(item)[item["jobs"][role]]
        jobs.profile(d, build, reader=role == "reader")
        if role == "worker":
            jobs.postgres(False)
            require(jobs.identity(jobs.MARK) == cid, "worker owner changed")
        else:
            require(jobs.query("postgres", jobs.READER_SQL) == "t|t|t|0|0", "reader still active")
    stage.docker("start", cid, timeout=60)
    for _ in range(60):
        current = stage.inspect(cid)
        require(current["State"]["Running"] and current["HostConfig"]["RestartPolicy"]["Name"] == "no",
                "owner failed startup")
        if role == "checkout":
            try:
                live_checkout()
            except Exception:
                time.sleep(1)
                continue
        elif current["State"]["Health"]["Status"] != "healthy":
            time.sleep(1)
            continue
        else:
            jobs.healthy(current, build, reader=role == "reader")
        stage.docker("update", "--restart=unless-stopped", cid)
        require(identity(stage.inspect(cid))["pid"] == current["State"]["Pid"], "owner restarted")
        return
    raise TimeoutError("original owner unavailable")


def live_checkout():
    require(json.loads(stage.run("curl", "--noproxy", "*", "-fsS", "--max-time", "3",
                                 "http://127.0.0.1:18723/api/checkout/config")) == {"mode": "live"},
            "checkout unavailable")


def restart(name, session, live, original, digest):
    path = trusted(ROOT / "maintenance-jobs.json")
    require(json.loads(path.read_bytes()) == dict(session=session, live=live, node=name,
                                                 owners=original, pair=digest)
            and not any(jobs.inventory()), "previous job set changed")
    for role in ("reader", "worker", "checkout"):
        if role in original:
            start_previous(role, original[role], live)
    current = owners(name, live)
    require(set(current) == set(original) and all(d["id"] == original[k]["id"] for k, d in current.items()),
            "different restored owner")
    path.unlink()
    stage.sync_dir(ROOT)
    return current
