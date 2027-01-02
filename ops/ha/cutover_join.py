"""Finish a controlled adoption while the DCS maintenance interlock is held."""
import csv
import json
import socket
import os
import time

from controller import require
from trio_manifest import ROOT, MAIN, approved, trusted
import trio_jobs as jobs
import trio_pair
import trio_stage as stage
import trio_worker as worker

import broker
import cutover_jobs as background
import cutover_reverse as reverse
from cutover_pg import systemctl, active, TARGET
from legacy_guard import inspect_host
from pre_promote import authorize


def services(name):
    units = ["xz-fencing.service", "xz-patroni.service", "xz-peer-status.service",
             "xz-writer.service", "xz-witness.service"]
    if name in MAIN:
        units.extend(["xz-worker-pg.socket", "xz-worker.service"])
    return units


def enroll(window):
    name = window.name
    require(name in MAIN and not inspect_host() and not any(jobs.inventory()), "unexpected owner")
    systemctl("start", "xz-worker-pg.socket")
    worker.LOCAL.mkdir(mode=0o700)
    trio_pair.enroll(name, window.session, window.live)
    # trio_pair emits its own ready and enrolled replies for the paired RPC.
    require(trusted(worker.MARKER).is_file(), "registration missing")


def activate(window):
    name = window.name
    require(not inspect_host() and not any(jobs.inventory()), "unexpected owner")
    window.postgres.peers()
    if name in MAIN:
        cfg = broker.policy()
        require(cfg == window.policy and cfg["allow_power"] is False and cfg["node"] == name,
                "unexpected local policy")
        path = broker.ROOT / "broker.json"
        old = path.read_bytes()
        require(json.loads(old) == cfg, "local policy moved")
        new = dict(cfg, allow_power=True)
        reverse.install(path, old, json.dumps(new, sort_keys=True).encode())
        require(broker.policy() == new and authorize("xz", name, "arm"), "candidate not armed")
    systemctl("start", "xz-witness.service", "xz-writer.service")


def route(window):
    name = window.name
    router = "/run/xz-writer/admin.sock"
    with socket.socket(socket.AF_UNIX) as client:
        client.settimeout(2)
        client.connect(router)
        client.sendall(b"show stat\n")
        client.shutdown(socket.SHUT_WR)
        lines = client.makefile("r").read(65536).splitlines()
    rows = {row["svname"]: row["status"] for row in csv.DictReader(lines) if row["svname"] in MAIN}
    if set(rows) != set(MAIN) or rows[jobs.OLD] != "UP" or rows[reverse.SG] != "MAINT":
        return False
    if not active("xz-data-pg.socket"):
        reverse.relays(name, True)
    for service in (["xz-data-pg"] + (["xz-data-fde"] if name in MAIN else [])):
        if not active(service):
            systemctl("start", service + ".service")
    stage.verify_pg_target(name, window.postgres.saved[TARGET], TARGET.read_bytes())
    return True


def launch(window):
    name = window.name
    require(not inspect_host() and route(window) and not any(jobs.inventory()), "unsafe owner launch")
    if name in MAIN:
        require(authorize("xz", name, "worker") is (name == jobs.OLD), "wrong worker authorization")
        cfg = json.loads(trusted(worker.MARKER).read_bytes())
        trio_pair.verify_enrollment(cfg)
        trio_pair.inactive(cfg, approved(cfg["release"]))
        jobs.stopped(window.jobs["checkout"]["id"])
        systemctl("start", "xz-worker.service")
    if name == jobs.OLD:
        jobs.stopped(window.jobs["worker"]["id"])
        reader = window.jobs["reader"]
        build = jobs.releases(approved(window.live))[approved(window.live)["jobs"]["reader"]]
        d = jobs.stopped(reader["id"])
        require(d["Image"] == reader["image"] and d["State"]["StartedAt"] == reader["started"],
                "old reader changed")
        jobs.profile(d, build, reader=True)
        jobs.guarded_lock(name, False, slot=2)
        stage.docker("start", reader["id"])
        for _ in range(60):
            current = stage.inspect(reader["id"])
            require(current["State"]["Running"], "reader exited")
            if current["State"]["Health"]["Status"] == "healthy":
                jobs.healthy(current, build, reader=True)
                stage.docker("update", "--restart=unless-stopped", reader["id"])
                break
            time.sleep(1)
        else:
            raise TimeoutError("reader not ready")


def healthy(window):
    name = window.name
    if not all(active(u) for u in services(name)) or inspect_host() or not route(window):
        return False
    if name == jobs.OLD:
        jobs.stopped(window.jobs["worker"]["id"])
        workers, readers = jobs.inventory()
        if len(workers) != 1 or len(readers) != 1 or workers[0]["State"]["Health"]["Status"] != "healthy":
            return False
        require(readers[0]["Id"] == window.jobs["reader"]["id"], "different reader")
        return jobs.verify(approved(window.live))
    require(not any(jobs.inventory()), "second owner running")
    if name in MAIN:
        pair, cfg, build = trio_pair.recorded(name, window.session, window.live)
        trio_pair.inactive(cfg, build)
    return True


def boot(window):
    require(healthy(window), "unhealthy HA service")
    units = services(window.name)
    systemctl("enable", *units)
    require(all(systemctl("is-enabled", unit) == "enabled" for unit in units), "boot policy not installed")


def reopen(window):
    require(healthy(window), "controlled owner unavailable")
    if window.name in MAIN:
        background.start_previous("checkout", window.jobs["checkout"], window.live)
        require(background.checkout()["id"] == window.jobs["checkout"]["id"], "checkout replaced")


def finish(window):
    require(healthy(window) and window.postgres.ready(window.lsn), "HA ownership changed")
    if window.name in MAIN:
        require(background.checkout()["id"] == window.jobs["checkout"]["id"], "checkout changed")
    require(all(systemctl("is-enabled", unit) == "enabled" for unit in services(window.name)), "boot changed")
    path = trusted(ROOT / "maintenance-jobs.json")
    require(json.loads(path.read_bytes()) == dict(session=window.session, live=window.live, node=window.name,
                                                 owners=window.jobs, pair=window.digest), "invalid receipt")
    archive = window.postgres.backup / "maintenance-jobs.json"
    with archive.open("xb") as out:
        out.write(path.read_bytes())
        out.flush()
        os.fsync(out.fileno())
    stage.sync_dir(archive.parent)
    path.unlink()
    stage.sync_dir(ROOT)
