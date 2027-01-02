"""Restore eligibility, never leadership. Cold starts still default to /bin/false."""
import fcntl
import http.client
import json
import os
from pathlib import Path
import stat
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE.parent / "rollout"), "/opt/xingzhi/rollout-trio"]
from adoption import TICKET
from broker import policy, etcd_client, Election, Instance, ControlPlane
from legacy_guard import inspect_host
from pre_promote import authorize
from trio_pair import MAIN, RECEIPT, recorded, worker, stage, jobs, trusted, require
from worker_guard import primary

RUNTIME = Path("/run/xz-patroni/patroni.yml")
STATE = Path("/run/xz-requalify/sample")
CREDENTIALS = Path("/run/credentials/xz-fencing.service")
COLD = dict(nofailover=True)
SYNC = dict(nofailover=True, sync_priority=2)
READY = dict(sync_priority=2)


def advance(config, hook, synced, arm, recheck):
    pg = config["postgresql"]
    require(pg["pre_promote"] == "/bin/false", "unexpected cold hook")
    if config["tags"] == COLD:
        config["tags"] = SYNC.copy()
        return
    require(config["tags"] == SYNC and synced, "waiting for synchronous replay")
    require(arm() is True, "broker did not arm")
    require(recheck() is True, "election or standby changed")
    pg["pre_promote"] = hook
    config["tags"] = READY.copy()


def unit_pid(unit):
    pid = int(stage.run("systemctl", "show", unit, "-p", "MainPID", "--value"))
    require(pid > 1, "inactive service")
    return pid


def loaded(node, tags):
    client = http.client.HTTPConnection("127.0.0.1", 8008, timeout=2)
    try:
        client.request("GET", "/patroni")
        response = client.getresponse()
        status = json.loads(response.read(16384))
        return (response.status == 200 and status["patroni"]["name"] == node
                and status["role"] == "replica" and status["state"] in ("running", "streaming")
                and not status.get("pause") and not status.get("failsafe_mode_is_active")
                and status.get("tags", {}) == tags)
    finally:
        client.close()


def sample(node, info, election, config):
    source = election.permits(node, "source")
    peer = source["leader"]
    require(peer in MAIN and peer != node and loaded(node, config["tags"]) and stage.database_writer(node) == peer
            and not primary(node) and not authorize("xz", node, "worker"), "unexpected owner")
    require(not inspect_host() and not os.path.lexists(TICKET), "legacy startup available")
    pids = [unit_pid(unit) for unit in ("xz-patroni", "xz-fencing", "xz-worker", "xz-witness", "xz-peer-status")]
    proc = Path("/proc") / str(pids[0])
    groups = next(line.split()[1:] for line in (proc / "status").read_text().splitlines()
                  if line.startswith("Groups:"))
    require(config["watchdog"] == dict(mode="required", device="/dev/watchdog0", safety_margin=-1)
            and str(Path("/dev/watchdog0").stat().st_gid) in groups
            and proc.stat().st_uid == RUNTIME.stat().st_uid != 0, "watchdog access missing")
    data = Path("/var/lib/xz-patroni/rejoin") / ("replica-" + source["revision"])
    require(config["postgresql"]["data_dir"] == str(data) and data.resolve() == data
            and (data / "standby.signal").is_file(), "not a cold replica")
    pair = json.loads(trusted(RECEIPT).read_bytes())
    receipt, cfg, build = recorded(node, pair["session"], pair["live"])
    require(receipt == pair and json.loads(trusted(worker.MARKER).read_bytes()) == cfg
            and not jobs.inventory()[0], "unexpected Worker")
    worker.verify_parked(cfg, build)
    row = jobs.query("postgres", """SELECT pg_postmaster_start_time(), received_tli,
        (pg_control_system()).system_identifier, current_setting('data_directory'), sender_host
        FROM pg_stat_wal_receiver WHERE pg_is_in_recovery() AND NOT pg_is_wal_replay_paused()
        AND current_setting('transaction_read_only')='on' AND sender_port=15432 AND status='streaming'
        AND received_tli=(pg_control_checkpoint()).timeline_id
        AND last_msg_receipt_time > clock_timestamp()-interval '10 seconds'
        AND pg_last_wal_replay_lsn() >= pg_last_wal_receive_lsn()
        AND pg_last_wal_replay_lsn() >= latest_end_lsn""", node=node).split("|")
    require(row[2:] == [info["system"], str(data), jobs.MESH[peer]], "replica not caught up")
    values, _ = election.snapshot()
    require(values["lease"] == source["lease"] and values["leader"] == peer
            and election.permits(node, "source") == source, "unstable lease")
    synced = json.loads(values["sync"]).get("sync_standby") == node
    return dict(source=source, pids=pids, row=row, pair=pair, tags=config["tags"]), synced


def stable(previous, current, now):
    return (previous.get("sample") == current and 0 <= now - previous["last"] <= 55
            and previous["since"] <= previous["last"])


def run(check):
    info = policy()
    node = info["node"]
    require(node in MAIN and set(info["candidates"]) == set(MAIN) and info["scope"] == "xz"
            and info["allow_power"] is True, "ineligible host")
    raw = RUNTIME.read_bytes()
    meta = RUNTIME.lstat()
    config = json.loads(raw)
    if config["tags"] == READY and not check:
        STATE.unlink(missing_ok=True)
        return
    hook = "/usr/bin/python3 /opt/xz-ha/pre_promote.py xz " + node
    original = json.loads(Path("/etc/xz-ha-replication/patroni.json").read_bytes())
    require(stage.checksum(HERE / "pre_promote.py") ==
            "358ffcc8969445f6045417411f0bdfd7fce1c686497c4511dfa97821470ac70d", "unexpected fencing hook")
    require(config["name"] == original["name"] == node and config["scope"] == "xz"
            and original["postgresql"]["pre_promote"] == hook and "bootstrap" not in config
            and config["tags"] in (COLD, SYNC, READY)
            and config["postgresql"]["pre_promote"] == (hook if config["tags"] == READY else "/bin/false")
            and RUNTIME.resolve() == RUNTIME and meta.st_nlink == 1 and stat.S_ISREG(meta.st_mode)
            and stat.S_IMODE(meta.st_mode) == 0o600, "unexpected Patroni runtime")
    os.environ["CREDENTIALS_DIRECTORY"] = str(CREDENTIALS)
    txn = etcd_client(CREDENTIALS, info["cluster_id"], identity="xz-broker-" + node)
    members = {name: Instance(**value) for name, value in info["members"].items()}
    election = Election(txn, "xz", info["system"], members)
    current, synced = sample(node, info, election, config)
    if not check:
        now = time.monotonic()
        old = json.loads(STATE.read_bytes()) if STATE.exists() else {}
        since = old["since"] if stable(old, current, now) else now
        STATE.write_text(json.dumps(dict(sample=current, since=since, last=now)))
        if now - since < 60 or (config["tags"] == SYNC and not synced):
            return
    target = members[current["source"]["leader"]]
    server, allowed = ControlPlane(CREDENTIALS).read(target)
    require(allowed and target.state(server) == "running", "fencing preflight failed")

    def unchanged():
        return policy() == info and sample(node, info, election, config) == (current, synced)

    require(unchanged(), "candidate changed")
    if check:
        require(config["tags"] != READY or synced, "not synchronous")
        print("verified replica, parked Worker, fencing and lease", node, synced)
        return
    advance(config, hook, synced, lambda: authorize("xz", node, "arm"), unchanged)
    with tempfile.NamedTemporaryFile(dir=RUNTIME.parent, delete=False) as tmp:
        tmp.write(json.dumps(config).encode())
        tmp.flush()
        os.fchown(tmp.fileno(), meta.st_uid, meta.st_gid)
        os.fsync(tmp.fileno())
    try:
        require(RUNTIME.lstat() == meta and RUNTIME.read_bytes() == raw
                and unit_pid("xz-patroni") == current["pids"][0]
                and election.permits(node, "source") == current["source"], "stale runtime")
        os.replace(tmp.name, RUNTIME)
    finally:
        Path(tmp.name).unlink(missing_ok=True)
    stage.run("systemctl", "kill", "--kill-whom=main", "--signal=HUP", "xz-patroni.service")
    STATE.unlink(missing_ok=True)
    for _ in range(12):
        if loaded(node, config["tags"]):
            print("confirmed replica tags", config["tags"])
            return
        time.sleep(1)
    raise RuntimeError("reload not confirmed")


if __name__ == "__main__":
    if sys.argv[1:] not in (["--check"], ["--apply"]):
        sys.exit("use --check or --apply")
    with open("/opt/xingzhi/.codex-gateway.lock", "rb") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            sys.exit(1 if sys.argv[1] == "--check" else 0)
        try:
            run(sys.argv[1] == "--check")
        except Exception as exc:
            if sys.argv[1] == "--apply":
                STATE.unlink(missing_ok=True)
            sys.exit("candidate held: " + type(exc).__name__)
