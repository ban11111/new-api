"""Root-only Worker handoff. No release RPC or application-start capability."""
import hashlib
import fcntl
import json
import os
from pathlib import Path
import re
import select
import sys
from contextlib import ExitStack

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import Journal, require
import trio_catalog as catalog
import trio_stage as stage
import trio_jobs as jobs
import trio_worker as worker
from trio_manifest import MAIN, ROOT, approved, key, target, trusted
from trio_job_probe import FIELDS, parked, pinned_worker

RECEIPT = ROOT / "worker-pair.json"


def validate(pair, node, local, session, live):
    require(set(pair) == {"session", "live", "members"} and pair["live"] == live
            and pair["session"] == session and re.fullmatch("[a-f0-9]{32}", session),
            "stale handoff")
    members = pair["members"]
    require(set(members) == set(MAIN) and node in MAIN and members[node] == local,
            "wrong Worker pair")
    for host, cfg in members.items():
        require(set(cfg) == {"host", "id", "ip", "release"} and cfg["host"] == host
                and cfg["release"] == local["release"] and re.fullmatch("[a-f0-9]{64}", cfg["id"])
                and cfg["ip"] in stage.pool(host), "unverified Worker candidate")
    require(len({cfg["id"] for cfg in members.values()}) == 2, "duplicate Worker identity")


def inactive(cfg, build):
    d = stage.inspect(cfg["id"])
    require(d["State"]["Status"] == "created" and not d["State"]["Running"]
            and not d["State"]["Pid"] and d["RestartCount"] == 0, "candidate already used")
    jobs.profile(d, build, controlled=cfg)


def event(**message):
    print(json.dumps(message), flush=True)


def receive():
    require(select.select([sys.stdin], [], [], 120)[0], "operator timeout")
    line = sys.stdin.buffer.readline(16385)
    require(len(line) <= 16384 and line.endswith(b"\n"), "lost operator")
    return json.loads(line)


def prepare(node, session, live):
    require(not os.path.lexists(RECEIPT) and not os.path.lexists(worker.MARKER), "previous handoff")
    item = approved(live)
    build = pinned_worker(item)
    stage.check(node, target(item, node))
    require(stage.source(node)["Id"] == stage.identity(node, target(item, node))["Id"], "Web moved")
    if node == jobs.OLD:
        jobs.verify(item)
        owner = stage.inspect(jobs.identity(jobs.MARK))
        template = stage.container_env(stage.env_of(owner))
        require(set(template) == FIELDS, "unexpected Worker settings")
        event(template=template)
    else:
        require(not any(jobs.inventory()), "unexpected job owner")
        event(ready=True)
        template = receive()["template"]
    keep = []
    with parked(node, live, template, keep=keep) as cfg:
        event(candidate=cfg)
        pair = receive()
        validate(pair, node, cfg, session, live)
        inactive(cfg, build)
        if node == jobs.OLD:
            jobs.verify(item)
            require(stage.inspect(jobs.identity(jobs.MARK))["State"]["Pid"] == owner["State"]["Pid"],
                    "legacy owner changed")
        catalog.persist(RECEIPT, json.dumps(pair, sort_keys=True).encode())
        keep.append(cfg["id"])
    event(sealed=True)


def recorded(node, session, live):
    pair = json.loads(trusted(RECEIPT).read_bytes())
    cfg = pair["members"][node]
    validate(pair, node, cfg, session, live)
    build = pinned_worker(approved(live))
    require(key(build) == cfg["release"], "Worker approval changed")
    return pair, cfg, build


def verify_enrollment(cfg):
    receipt = json.loads(trusted(RECEIPT).read_bytes())
    require(recorded(cfg["host"], receipt["session"], receipt["live"])[1] == cfg,
            "Worker not enrolled in approved pair")


def standby(node, session, live):
    """Read-only preflight, never authorize a promotion or run a job."""
    pair, cfg, build = recorded(node, session, live)
    require(json.loads(trusted(worker.MARKER).read_bytes()) == cfg, "standby registration changed")
    require(not jobs.inventory()[0], "Worker already active")
    stage.run("systemctl", "is-active", "--quiet", "xz-worker.service")
    worker.verify_parked(cfg, build)
    require(recorded(node, session, live)[0] == pair
            and json.loads(trusted(worker.MARKER).read_bytes()) == cfg
            and not jobs.inventory()[0], "standby changed during verification")
    event(parked=True)


def cancel(node, session, live):
    _, cfg, build = recorded(node, session, live)
    require(not os.path.lexists(worker.MARKER), "enrolled candidate cannot be discarded")
    cid = cfg["id"]
    if stage.docker("ps", "-aq", "--no-trunc", "--filter", "id=" + cid):
        d = stage.inspect(cid)
        require(d["Id"] == cid and d["State"]["Status"] == "created" and not d["State"]["Running"]
                and not d["State"]["Pid"] and d["RestartCount"] == 0
                and d["Image"] == build["image"] and d["Name"] == "/xingzhi-ha-worker-" + build["sha"][:12]
                and d["HostConfig"]["RestartPolicy"]["Name"] == "no"
                and d["NetworkSettings"]["Networks"][stage.NETWORK]["IPAMConfig"]["IPv4Address"] == cfg["ip"],
                "unsafe candidate cleanup")
        stage.docker("rm", cid)
    require(not stage.docker("ps", "-aq", "--no-trunc", "--filter", "id=" + cid), "candidate still present")
    RECEIPT.unlink()
    stage.sync_dir(ROOT)
    event(cancelled=True)


def enroll(node, session, live):
    sys.path.append("/opt/xz-ha")
    from legacy_guard import inspect_host
    pair, cfg, build = recorded(node, session, live)
    require(not os.path.lexists(worker.MARKER) and not inspect_host() and not any(jobs.inventory()),
            "previous owner or independent startup path")
    require(stage.maintenance_admission(node, target(approved(live), node), "paused", session),
            "Web not drained")
    stage.run("systemctl", "is-active", "--quiet", "xz-worker-pg.socket")
    require(stage.run("systemctl", "show", "-p", "ActiveState", "--value", "xz-worker.service") == "inactive",
            "supervisor not stopped")
    worker.binding(node, build)
    inactive(cfg, build)
    event(ready=pair)
    require(receive() == {"commit": pair}, "candidate receipt mismatch")
    require(not inspect_host() and not any(jobs.inventory()) and recorded(node, session, live)[0] == pair,
            "ownership changed during handoff")
    require(stage.maintenance_admission(node, target(approved(live), node), "paused", session),
            "admission reopened")
    inactive(cfg, build)
    catalog.persist(worker.MARKER, json.dumps(cfg, sort_keys=True).encode())
    event(enrolled=True)


def revoke(node, session, live):
    pair, cfg, build = recorded(node, session, live)
    require(stage.run("systemctl", "show", "-p", "ActiveState", "--value", "xz-worker.service") == "inactive"
            and not any(jobs.inventory()), "owners not drained")
    require(stage.maintenance_admission(node, target(approved(live), node), "paused", session),
            "admission reopened")
    d = stage.inspect(cfg["id"])
    if d["State"]["Status"] == "created":
        inactive(cfg, build)
    else:
        jobs.stopped(cfg["id"])
        jobs.profile(d, build, controlled=cfg)
    require(json.loads(trusted(worker.MARKER).read_bytes()) == cfg, "unexpected owner")
    event(ready=pair)
    require(receive() == {"commit": pair}, "rollback receipt mismatch")
    require(not any(jobs.inventory()) and json.loads(trusted(worker.MARKER).read_bytes()) == cfg
            and stage.run("systemctl", "show", "-p", "ActiveState", "--value", "xz-worker.service") == "inactive",
            "owner changed during rollback")
    worker.MARKER.unlink()
    stage.sync_dir(worker.MARKER.parent)
    event(revoked=True)


def run(action, session, live):
    require(os.geteuid() == 0 and __debug__ and re.fullmatch("[a-f0-9]{32}", session),
            "operator session required")
    os.umask(0o077)
    node = trusted(ROOT / "host").read_text().strip()
    require(node in MAIN, "not a Worker node")
    with ExitStack() as stack:
        if node == jobs.OLD:
            journal = Journal(ROOT)
            stack.enter_context(journal.lock())
            state = journal.read()
            require(key(state["live"]) == live == state["rollback_verified"]
                    and not any(state.get(k) for k in ("pending", "running", "trial", "retired", "offline",
                                                      "behind", "interrupted", "auto_aux")), "unsafe queue")
            if action == "prepare":
                require(not state.get("frozen"), "unexpected freeze")
            if action in ("enroll", "revoke"):
                require(state.get("frozen"), "release queue must be frozen")
        lock = stack.enter_context(open("/opt/xingzhi/.codex-gateway.lock", "a"))
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        {"prepare": prepare, "cancel": cancel, "enroll": enroll,
         "revoke": revoke, "standby": standby}[action](node, session, live)


def service_proof(node, item):
    """Inspect local processes and the actual writer's locks under the fleet lock."""
    sys.path.append("/opt/xz-ha")
    from worker_guard import primary
    from pre_promote import authorize
    from legacy_guard import inspect_host

    require(node in MAIN and not inspect_host() and os.path.lexists("/etc/xz-ha/route.json"),
            "uncontrolled job host")
    receipt = json.loads(trusted(RECEIPT).read_bytes())
    pair, cfg, build = recorded(node, receipt["session"], receipt["live"])
    require(json.loads(trusted(worker.MARKER).read_bytes()) == cfg and build == pinned_worker(item),
            "unapproved Worker pair")
    for unit in ("xz-worker", "xz-fencing", "xz-patroni"):
        stage.run("systemctl", "is-active", "--quiet", unit)
    writer = stage.database_writer(node)
    workers, readers = jobs.inventory()
    require(len(readers) == int(node == jobs.OLD), "unexpected reader count")
    if readers:
        reader, = readers
        require(reader["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped", "reader restart policy")
        jobs.healthy(reader, jobs.releases(item)[item["jobs"]["reader"]], reader=True, paired=True)
    if node == writer:
        require(primary(node) and authorize("xz", node, "worker")
                and [d["Id"] for d in workers] == [cfg["id"]], "unverified Worker owner")
        jobs.healthy(workers[0], build, controlled=cfg)
        jobs.guarded_lock(node, True)
        jobs.guarded_lock(node, True, slot=2)
    else:
        require(not workers and not primary(node) and not authorize("xz", node, "worker"),
                "standby owns Worker")
        worker.verify_parked(cfg, build)
        require(jobs.query("postgres", """SELECT pg_is_in_recovery(), current_setting('transaction_read_only'),
            NOT pg_is_wal_replay_paused(), sender_host, status FROM pg_stat_wal_receiver
            WHERE received_tli=(pg_control_checkpoint()).timeline_id AND sender_port=15432""", node=node)
                == "t|on|t|" + jobs.MESH[writer] + "|streaming", "wrong replica")
    identity = jobs.query("new_api", """SELECT (pg_control_system()).system_identifier,
        (pg_control_checkpoint()).timeline_id, max(revision) FROM runtime_revisions""", node=node)
    require(re.fullmatch(r"\d+\|\d+\|\d+", identity) and stage.database_writer(node) == writer
            and authorize("xz", node, "worker") is (node == writer), "role changed")
    if node == MAIN[0]:
        lease = authorize("xz", node, "backup")
        require(lease and lease["leader"] == writer and lease["system"] == identity.split("|")[0],
                "unverified leader lease")
    return dict(writer=writer, identity=identity, session=pair["session"],
                pair=hashlib.sha256(json.dumps(pair, sort_keys=True).encode()).hexdigest())


if __name__ == "__main__":
    run(*sys.argv[1:])
