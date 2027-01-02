"""Old host only. Invoke under the release lock and the locked node session.

The worker owns its own immutable generation, fixed address and PostgreSQL
advisory lock. The independent Sixoner reader has a separate credential
bundle, lifecycle and advisory lock. Both follow the approved job generation.
"""
import argparse
from contextlib import contextmanager
import fcntl
import json
import os
from pathlib import Path
import re
import resource
import sys
import tempfile
import time

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import require, Journal
from urllib.parse import unquote, urlsplit
from traffic import Unsafe
from trio_manifest import MESH, ROOT, approved, key, trusted
import trio_catalog as deployment
from trio_stage import (
    container_env,
    NETWORK, OLD, DATA, MAIL, RUNTIME, bridge, checksum, docker, endpoints,
    runtime_revision, check_switches, env_of, image_check, inspect, mounted_config, price_mounts, run,
)


MARK = Path("/etc/xz-data-app/worker.id")
ADDRESS = "172.22.0.5"
# This worker predates read-only price mounts, although its Web already used them.
LEGACY_WORKER = "89ec011a4e94a52121ada92b1b9bbc03e6dbc6b0"
SQL = """
BEGIN READ ONLY;
SET LOCAL statement_timeout='3s';
SELECT NOT pg_is_in_recovery(),
       current_setting('synchronous_commit')='remote_apply',
       EXISTS (SELECT FROM pg_stat_replication
               WHERE ({sync_peer})
                 AND sync_state='sync' AND state='streaming'),
       count(*),
       count(*) FILTER (WHERE a.datname='new_api' AND a.usename='new_api'
                        AND a.client_addr='127.0.0.1' AND l.objsubid=2
                        AND l.mode='ExclusiveLock' AND l.granted)
FROM pg_locks l LEFT JOIN pg_stat_activity a USING(pid)
WHERE locktype='advisory' AND classid=193333 AND objid=1;
ROLLBACK;
"""


LIVE_SOURCES = """
BEGIN READ ONLY;
SET LOCAL statement_timeout='3s';
SELECT COALESCE(json_agg(json_build_array(origin, source, epoch)), '[]'::json)
FROM inventory_platforms WHERE mode = 'live';
ROLLBACK;
"""


def query(database, sql, *, node=OLD):
    rt = Path(RUNTIME[node]) / "usr"
    return run(
        "runuser", "-u", "starlacepg", "--", "env",
        "LD_LIBRARY_PATH=" + str(rt / "lib/x86_64-linux-gnu"),
        str(rt / "lib/postgresql/16/bin/psql"), "-XqAtw", "-v", "ON_ERROR_STOP=1",
        "-h", "/run/starlace-pg-standby", "-p", "15432", "-U", "postgres", database,
        data=sql.encode(), timeout=8,
    )


def postgres(occupied):
    reply = query("postgres", SQL.format(sync_peer="application_name='xz_contabo' AND client_addr='10.79.44.2'"))
    require(reply == ("t|t|t|1|1" if occupied else "t|t|t|0|0"),
            "unverified Contabo synchronization or worker advisory lock")


def guarded_lock(node, occupied, *, slot=1):
    require(slot in (1, 2), "invalid job or reader host")
    require(node in deployment.MAIN, "ineligible database host")
    peers = [f"(application_name='{name}' AND client_addr='{ip}')" for name, ip in MESH.items() if name != node and (slot == 1 or name in deployment.MAIN)]
    sql = SQL.format(sync_peer=" OR ".join(peers)).replace("objid=1", f"objid={slot}")
    if slot == 2 and node != OLD:
        sql = sql.replace("a.client_addr='127.0.0.1'", f"a.client_addr='{MESH[OLD]}'")
    require(query("postgres", sql, node=node) == ("t|t|t|1|1" if occupied else "t|t|t|0|0"),
            "controlled primary, synchronous peer or job lock unverified")


def releases(item, *extra):
    """Any approval of the same SHA must identify the very same artifact."""
    require(approved(key(item)) == item and set(item.get("jobs", {})) == {"reader", "worker"},
            "explicit approved job pins required")
    needed = {item["sha"], *item["jobs"].values(), *extra}
    by_sha = {}
    variants = {}
    for p in trusted(ROOT / "approved", directory=True).iterdir():
        if not re.fullmatch("[0-9a-f]{64}", p.name):
            continue
        release = approved(p.name)
        sha = release["sha"]
        if sha not in needed:
            continue
        build = {field: release[field] for field in ("sha", "version", "digest", "image")}
        if sha != LEGACY_WORKER and "billing_sha256" in release:
            build["billing_sha256"] = release["billing_sha256"]
        if "catalog_sha256" in release:
            build["catalog_sha256"] = release["catalog_sha256"]
        if "config_parent" in release:
            build["slot"] = release["catalog_sha256"][:16]
            variants[sha,release["catalog_sha256"]] = build
            continue
        require(by_sha.setdefault(sha, build) == build, "ambiguous approved job artifact")
    require(set(by_sha) == needed, "missing approval for a pinned job")
    for (sha,pin), variant in variants.items():
        require(all(variant[k] == by_sha[sha][k] for k in ("version","digest","image")),
                "configuration variant changed the binary")
        if pin == item.get("catalog_sha256") and sha == item["jobs"]["worker"]:
            by_sha[sha] = variant
    worker = by_sha[item["jobs"]["worker"]]
    require(worker.get("catalog_sha256") == item.get("catalog_sha256"), "worker catalog differs from Web")
    if "billing_sha256" in worker:
        require(worker["billing_sha256"] == item.get("billing_sha256"), "worker price pin differs from Web")
    return by_sha


def identity(path):
    cid = trusted(path).read_text().strip()
    require(re.fullmatch("[a-f0-9]{64}", cid), "invalid job identity")
    return cid


def worker_name(sha, slot=None):
    return "xingzhi-data-worker-" + sha[:8] + ("-" + slot if slot else "")


def revision(d):
    return d["Config"]["Labels"]["org.opencontainers.image.revision"]


def private_json(state, filename, *, startup=False):
    data = mounted_config(OLD, state, "/run/starlace-email/" + filename, startup=startup)
    try:
        return json.loads(data.decode("utf-8"))
    except (ValueError, RecursionError):
        raise Unsafe("invalid worker configuration: " + filename) from None


def check_inventory_sources(state, sources=None, *, node=OLD):
    # Compare with the existing live bindings, not a fixed platform count.
    # An incomplete handover can otherwise silently demote platforms to unbound.
    if sources is None:
        sources = private_json(state, "inventory-sources.json")
    require(isinstance(sources, dict) and sources, "empty inventory-sources.json")
    accounts = set()
    live = {}
    for origin, source in sources.items():
        require(re.fullmatch(r"https://[A-Za-z0-9.-]+(:[0-9]+)?", origin)
                and isinstance(source, dict), "invalid inventory source")
        channel, account, unit = (source.get(k) for k in ("Channel", "Account", "Unit"))
        interval = source.get("MinSeconds", 0)
        require(type(channel) is int and channel > 0
                and all(isinstance(v, str) and v.strip() for v in (account, unit))
                and account not in accounts and source.get("Mode") in ("live", "shadow")
                and type(interval) is int and 0 <= interval <= 86400, "invalid inventory binding")
        accounts.add(account)
        if source["Mode"] == "live":
            live[origin] = [channel, account + "/" + unit]
    bindings = json.loads(query("new_api", LIVE_SOURCES, node=node))
    require(bindings and all(live.get(origin) == [channel, epoch]
                             for origin, channel, epoch in bindings),
            "missing or changed live inventory binding")


def check_worker_config(env, state, managed=False, *, node=OLD):
    config = None
    if managed:
        row = json.loads(query("new_api", "SELECT json_build_array(revision, body::json) "
                               "FROM runtime_revisions ORDER BY revision DESC LIMIT 1;", node=node))
        revision, config = row
        require(revision > 0 and type(config["Commerce"]) is bool and type(config["Inventory"]) is bool,
                "invalid runtime switches")
        if state["Running"] and state.get("Health", {}).get("Status") == "healthy":
            require(runtime_revision(state, "background") == revision, "stale worker configuration")
    else:
        check_switches(OLD, env, state)
    require((env.get("TEXT_ALERT_ENABLED") == "true" or (deployment.PIN in env and env.get("TEXT_ALERT_ENABLED") == "false"))
            and env.get("TEXT_ALERT_FILE") == "/run/starlace-email/text-alert.json"
            and "INVENTORY_SOURCES_FILE" not in env and "INVENTORY_ALERT_FILE" not in env,
            "unexpected worker alert settings")
    topics = set()
    for filename in ("inventory-alert.json", "text-alert.json"):
        if deployment.PIN in env:
            directory = deployment.directory(env[deployment.PIN], "worker")
            pair = json.loads(trusted(directory / filename).read_bytes())
        else:
            pair = private_json(state, filename, startup=True)
        if managed:
            topic = config["TextTopic" if filename == "text-alert.json" else "InventoryTopic"]
        else:
            topic = private_json(state, filename + ".topic", startup=True)
        require(isinstance(pair, list) and len(pair) == 2
                and isinstance(pair[0], str) and re.fullmatch(r"[0-9]+:[A-Za-z0-9_-]+", pair[0])
                and isinstance(topic, dict) and type(topic.get("chat_id")) is int
                and -(2**63) <= topic["chat_id"] < 0 and isinstance(pair[1], str) and pair[1]
                # sendTextAlert overrides the legacy chat. NewInventorySender requires equality.
                and (managed or filename == "text-alert.json" or pair[1] == str(topic["chat_id"]))
                and type(topic.get("message_thread_id")) is int and 0 < topic["message_thread_id"] < 2**63,
                "invalid worker alert destination: " + filename)
        topics.add((topic["chat_id"], topic["message_thread_id"]))
    require(len(topics) == 2, "inventory and text alerts share a topic")
    check_inventory_sources(state, config["Sources"] if managed else None, node=node)


READER_SQL = SQL.format(sync_peer="application_name='xz_contabo' AND client_addr='10.79.44.2'").replace(
    "objid=1", "objid=2"
)
READER_TMPFS = {
    "/data": "mode=0700,size=64m",
    "/tmp": "mode=0700,size=32m",
    "/run/background": "mode=0700,size=1m",
}
READER_LOCAL = set(
    """NODE_TYPE NODE_NAME HOST PORT ENABLE_PPROF BATCH_UPDATE_ENABLED PATH
SQL_MAX_IDLE_CONNS SQL_MAX_OPEN_CONNS REDIS_POOL_SIZE SYNC_FREQUENCY EMAIL_AUTH_DIR
SIXONER_USAGE_WORKER SIXONER_READ_KEY_FILE TEXT_BILLING_SHADOW_DIR""".split()
)
READER_CHANNEL = "starlace:sixoner:disconnect:26"


def reader_changed(source, item):
    return source["jobs"]["reader"] != item["jobs"]["reader"] or (
        item["jobs"]["reader"] == item["jobs"]["worker"]
        and source.get("catalog_sha256") != item.get("catalog_sha256")
    )


def parked_reader(build):
    d = inspect(reader_name(build))
    profile(d, build, reader=True)
    require(
        d["HostConfig"]["RestartPolicy"]["Name"] == "no"
        and d["State"]["Status"] in ("exited", "created")
        and d["State"]["ExitCode"] == 0
        and not d["State"]["OOMKilled"],
        "reader not parked cleanly",
    )
    if "catalog_sha256" not in build:
        require(
            identity(Path("/var/lib/xz-sixoner-" + build["sha"][:8]) / "container.id") == d["Id"],
            "legacy reader changed",
        )
    return d


def stage_reader(build):
    image_check(build)
    name = reader_name(build)
    if not docker("ps", "-aq", "--filter", "name=^/" + name + "$"):
        _, readers = inventory()
        require(len(readers) == 1, "missing reader predecessor")
        src = env_of(readers[0])
        env = {k: src[k] for k in READER_LOCAL - {"EMAIL_AUTH_DIR"}}
        pin = build["catalog_sha256"]
        env.update(
            NODE_NAME=name,
            EMAIL_AUTH_DIR=deployment.MOUNT,
            SIXONER_READ_KEY_FILE=deployment.MOUNT + "/" + deployment.READER_KEY,
        )
        env[deployment.PIN] = pin
        require(not any(any(c in v for c in "\r\n\0") for v in env.values()), "unsafe reader environment")
        data = "".join(f"{k}={v}\n" for k, v in env.items()).encode()
        mount = deployment.directory(pin, "reader")
        tmpfs = [a for dst, opt in READER_TMPFS.items() for a in ("--tmpfs", dst + ":" + opt)]
        docker(
            "create",
            "--name",
            name,
            "--pull=never",
            "--restart=no",
            "--network",
            NETWORK,
            "--read-only",
            "--cap-drop=ALL",
            "--security-opt=no-new-privileges:true",
            "--env-file",
            "/dev/stdin",
            *tmpfs,
            "--mount",
            f"type=bind,src={mount},dst={deployment.MOUNT},readonly",
            "--health-cmd",
            "test -s /run/background/ready",
            "--health-interval=5s",
            "--health-timeout=3s",
            "--health-retries=3",
            "--health-start-period=30s",
            "--log-driver=json-file",
            "--log-opt=max-size=20m",
            "--log-opt=max-file=3",
            build["image"],
            data=data,
            timeout=90,
        )
    parked_reader(build)


def reader_redis(worker, *args):
    url = urlsplit(env_of(worker)["REDIS_CONN_STRING"])
    root = RUNTIME[OLD]
    return run(
        "nsenter",
        "-t",
        str(worker["State"]["Pid"]),
        "-n",
        "--",
        root + "/usr/bin/redis-cli",
        "--raw",
        "-h",
        url.hostname,
        "-p",
        str(url.port),
        *args,
        timeout=6,
        env={
            "PATH": "/usr/bin:/bin",
            "HOME": "/nonexistent",
            "LD_LIBRARY_PATH": root + "/usr/lib/x86_64-linux-gnu",
            "REDISCLI_AUTH": unquote(url.password),
        },
    )


def handoff_reader(old, new):
    workers, readers = inventory()
    require(
        len(workers) == 1 and workers[0]["Id"] == identity(MARK) and len(readers) <= 1,
        "ambiguous reader handoff",
    )
    worker = workers[0]
    previous = inspect(reader_name(old))
    target = inspect(reader_name(new))
    gate = READER_CHANNEL + ":draining"
    if readers and readers[0]["Id"] == previous["Id"]:
        healthy(previous, old, reader=True)
        parked_reader(new)
        if "catalog_sha256" not in old:
            # Legacy scans cannot query or debit without the short-lived probe.
            # Fence Pub/Sub atomically with the new Web publishers. Old replies
            # have a hard 16-second deadline; no new work may enter meanwhile.
            env = env_of(previous)
            root = Path("/proc", str(previous["State"]["Pid"]), "root")
            require(
                env["TEXT_BILLING_SHADOW_DIR"] == "/run/accounting"
                and "DISCONNECT_BILLING_MODE" not in env
                and not os.path.lexists(root / "run/accounting/settlement-probe.json"),
                "legacy settlement active",
            )
            require(
                reader_redis(worker, "SET", gate, target["Id"], "NX", "EX", "90") == "OK", "reader fence busy"
            )
            time.sleep(18)
            require(
                reader_redis(worker, "GET", gate) == target["Id"]
                and inspect(previous["Id"])["State"]["Pid"] == previous["State"]["Pid"],
                "reader fence changed",
            )
        docker("update", "--restart=no", previous["Id"])
        docker("stop", "--timeout=-1", previous["Id"], timeout=600)
    stopped(previous["Id"])
    _, readers = inventory()
    if not readers:
        target = parked_reader(new)
        require(query("postgres", READER_SQL) == "t|t|t|0|0", "reader lock still held")
        docker("start", target["Id"], timeout=90)
    else:
        require(readers[0]["Id"] == target["Id"], "unrecognized reader owner")
    for _ in range(60):
        current = inspect(target["Id"])
        require(current["State"]["Running"], "reader exited")
        if current["State"]["Health"]["Status"] == "healthy":
            healthy(current, new, reader=True)
            break
        time.sleep(1)
    else:
        raise Unsafe("reader readiness timeout")
    # An empty JSON object is rejected before any lookup. PUBLISH reports
    # subscription count without granting the application Redis admin access.
    require(reader_redis(worker, "PUBLISH", READER_CHANNEL, "{}") == "1", "reader subscription not unique")
    docker("update", "--restart=unless-stopped", current["Id"])
    if "catalog_sha256" not in old:
        reader_redis(
            worker,
            "EVAL",
            "if redis.call('get',KEYS[1])==ARGV[1] then return redis.call('del',KEYS[1]) end return 0",
            "1",
            gate,
            target["Id"],
        )


def reader_name(build):
    return "xingzhi-sixoner-" + build["sha"][:8] + ("-" + build["slot"] if "slot" in build else "")


def controlled_name(build):
    suffix = "-" + build["catalog_sha256"][:16] if "config_parent" in build else ""
    return "xingzhi-ha-worker-" + build["sha"][:12] + suffix


def profile(d, build, reader=False, *, controlled=None):
    cfg, host = d["Config"], d["HostConfig"]
    labels = cfg["Labels"]
    env = env_of(d)
    name = reader_name(build) if reader else worker_name(build["sha"], build.get("slot"))
    node, address = OLD, ADDRESS
    if controlled:
        require(not reader and controlled["host"] in deployment.MAIN, "invalid candidate host")
        node, address = controlled["host"], controlled["ip"]
        name = controlled_name(build)
        require(host["RestartPolicy"]["Name"] == "no" and d["Id"] == controlled["id"]
                and labels.get("xingzhi.runtime") == "postgres-v1"
                and "LOG_SQL_DSN" not in env and "PGHOST" not in env
                and host.get("AutoRemove") is False, "unsafe controlled worker")
    require(d["Name"] == "/" + name and env["NODE_NAME"] == name
            and d["Image"] == build["image"] and revision(d) == build["sha"]
            and labels["org.opencontainers.image.version"] == build["version"]
            and cfg["Entrypoint"] == ["/new-api"] and not cfg.get("Cmd")
            and cfg.get("StopSignal") in ("", "SIGTERM", None)
            and not host["PortBindings"] and not host["PublishAllPorts"]
            and host["NetworkMode"] == NETWORK and not host["Privileged"]
            and host["CapDrop"] == ["ALL"] and not host.get("CapAdd")
            and "no-new-privileges:true" in host["SecurityOpt"]
            and env.get("BATCH_UPDATE_ENABLED") == "false" and env.get("ENABLE_PPROF") == "false",
            "unexpected job artifact, network or privileges")
    bindings = {(m["Source"], m["Destination"], m["RW"])
                for m in d["Mounts"] if m["Type"] == "bind"}
    if reader and (pin := build.get("catalog_sha256")):
        require(
            env.get(deployment.PIN) == pin
            and env.get("SIXONER_USAGE_WORKER") == "true"
            and env["SIXONER_READ_KEY_FILE"] == deployment.MOUNT + "/" + deployment.READER_KEY
            and env["NODE_TYPE"] == "slave"
            and env["HOST"] == "127.0.0.1"
            and env["EMAIL_AUTH_DIR"] == deployment.MOUNT
            and env["TEXT_BILLING_SHADOW_DIR"] == "/run/accounting"
            and host["ReadonlyRootfs"]
            and host["Tmpfs"] == READER_TMPFS
            and cfg["Healthcheck"]["Test"] == ["CMD-SHELL", "test -s /run/background/ready"]
            and set(env)
            == READER_LOCAL
            | deployment.READER_SETTINGS
            | deployment.READER_SECRETS
            | {deployment.PIN, "TEXT_ALERT_ENABLED"}
            and bindings == {(str(deployment.verify_mount(d, pin, "reader")), deployment.MOUNT, False)}
            and all(m["Type"] in ("bind", "tmpfs") for m in d["Mounts"]),
            "unexpected managed usage reader",
        )
    elif reader:
        require(host["ReadonlyRootfs"] and env["NODE_TYPE"] == "slave"
                and env["HOST"] == "127.0.0.1" and env["PORT"] == "3000"
                and env["SIXONER_USAGE_MODE"] == "apply"
                and env["SIXONER_USAGE_WORKER"] == "true"
                and env["SIXONER_READ_KEY_FILE"] == "/run/sixoner/read-key"
                and {(dst, rw) for _, dst, rw in bindings} == {
                    ("/run/sixoner", False), ("/run/accounting/procurement.json", False)
                }, "unexpected usage reader")
    else:
        pin = env.get(deployment.PIN)
        require(pin == build.get("catalog_sha256") and bool(pin) == (labels.get("xingzhi.catalog") == "postgres-v1"),
                "unexpected worker catalog")
        mail = deployment.verify_mount(d, pin, "worker") if pin else MAIL[OLD]
        mounts = {(str(DATA[node]), "/data", True), (str(mail), deployment.MOUNT, False)}
        if controlled:
            from trio_worker import local_mounts
            mounts.update(local_mounts(node, pin, d))
        prices = price_mounts(env, build.get("billing_sha256"))
        mounts.update((str(path), dst, False) for dst, path in prices.items())
        require(env["NODE_TYPE"] == "worker" and "GENERATION_CONTROL_DIR" not in env
                and not any(k.startswith("SIXONER_") for k in env)
                and env["FDE_STRIPE_RECONCILE_LIVE"] == "true"
                and cfg["Healthcheck"]["Test"] == ["CMD-SHELL", "test -s /run/background/ready"]
                and host["Tmpfs"] == {"/run/background": "mode=0700,size=1m"}
                and bindings == mounts
                and all(m["Type"] in ("bind", "tmpfs") for m in d["Mounts"])
                and d["NetworkSettings"]["Networks"][NETWORK]["IPAMConfig"]["IPv4Address"] == address,
                "worker configuration changed")
        if d["State"]["Running"]:
            root = Path("/proc", str(d["State"]["Pid"]), "root")
            for dst, path in prices.items():
                require((root / dst.lstrip("/")).samefile(path), "stale worker price mount")
        list(endpoints(node, env))
        check_worker_config(env, d["State"], labels.get("xingzhi.runtime") == "postgres-v1", node=node)
    return env


def healthy(d, build, reader=False, *, controlled=None, paired=False):
    profile(d, build, reader, controlled=controlled)
    state = d["State"]
    pid = state["Pid"]
    require(state["Running"] and state["Status"] == "running" and not state["OOMKilled"]
            and pid > 1 and state["Health"]["Status"] == "healthy", "job is not healthy")
    proc = Path("/proc") / str(pid)
    require(checksum(proc / "exe") == build["digest"], "running job binary mismatch")
    if reader and build.get("catalog_sha256"):
        ready = proc / "root/run/background/ready"
        require(
            ready.read_text() == build["version"]
            and 0 <= time.time() - ready.stat().st_mtime < 30
            and runtime_revision(state, "background")
            == int(query("new_api", "SELECT max(revision) FROM runtime_revisions;")),
            "reader heartbeat missing",
        )
        if paired:
            require(os.path.lexists("/etc/xz-ha/worker.json"), "missing paired reader")
        elif os.path.lexists("/etc/xz-ha/worker.json"):
            guarded_lock(OLD, True, slot=2)
        else:
            require(query("postgres", READER_SQL) == "t|t|t|1|1", "reader lock missing")
        require(
            not run("nsenter", "-t", str(pid), "-n", "--", "ss", "-Hlnt", "sport", "=", "3000"),
            "reader opened an HTTP listener",
        )
    elif reader:
        marker = Path("/var/lib/xz-sixoner-" + build["sha"][:8]) / "container.id"
        require(identity(marker) == d["Id"], "unexpected usage reader identity")
        listeners = run("nsenter", "-t", str(pid), "-n", "--", "ss", "-Hlnt").splitlines()
        addresses = {line.split()[3] for line in listeners}
        require("127.0.0.1:3000" in addresses and all(a.startswith("127.") for a in addresses),
                "usage reader is externally reachable")
    else:
        ready = proc / "root/run/background/ready"
        require(d["NetworkSettings"]["Networks"][NETWORK]["IPAddress"] == (controlled["ip"] if controlled else ADDRESS)
                and ready.is_file() and not ready.is_symlink()
                and ready.read_text() == build["version"]
                and 0 <= time.time() - ready.stat().st_mtime < 30
                and not os.path.lexists(ready.with_name("review")),
                "unconfirmed worker heartbeat or deliveries")
    final = inspect(d["Id"])
    require(final["State"]["Pid"] == pid and final["State"]["Running"], "job restarted")


def inventory():
    """Include stopped jobs with restart policies and legacy entry points."""
    ids = set()
    for match in ("name=^/xingzhi-", "network=" + NETWORK):
        ids.update(docker("ps", "-aq", "--no-trunc", "--filter", match).split())
    require(ids, "job inventory missing")
    workers, readers = [], []
    for d in json.loads(docker("inspect", "--type=container", *sorted(ids))):
        auto = d["HostConfig"]["RestartPolicy"]["Name"] != "no"
        if not auto and d["State"]["Status"] in ("exited", "created"):
            continue
        env = env_of(d)
        if any(k.startswith("SIXONER_") for k in env):
            readers.append(d)
        if env.get("NODE_TYPE") == "worker":
            workers.append(d)
        require(d["Name"] != "/xingzhi-gateway-1", "legacy owner still active")
    return workers, readers


def owners(reader):
    workers, readers = inventory()
    require(len(readers) == 1 and readers[0]["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped",
            "independent reader ownership is ambiguous")
    healthy(readers[0], reader, reader=True)
    require(len(workers) <= 1, "multiple worker owners")
    return workers[0] if workers else None


def verify(item):
    builds = releases(item)
    bridge(OLD)
    job = owners(builds[item["jobs"]["reader"]])
    if os.path.lexists("/etc/xz-ha/worker.json"):
        from trio_worker import verify_running
        require(job is not None, "no controlled Worker on coordinator")
        return verify_running(job, item)
    require(job is not None and job["Id"] == identity(MARK)
            and job["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped",
            "unconfirmed active worker")
    healthy(job, builds[item["jobs"]["worker"]])
    postgres(True)
    return True


@contextmanager
def exclusive():
    require(os.geteuid() == 0 and MARK.parent.resolve() == MARK.parent
            and MARK.parent.stat().st_uid == 0 and not MARK.parent.stat().st_mode & 0o022,
            "untrusted worker state")
    fd = os.open(MARK.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield fd
    finally:
        os.close(fd)


def worker_environment(previous, name, build):
    env = dict(env_of(previous), NODE_NAME=name)
    env.pop(deployment.PIN, None)
    if pin := build.get("catalog_sha256"):
        env[deployment.PIN] = pin
        env.update(deployment.environment(pin, "worker"))
    return env


def prepared(build, previous):
    next_job = inspect(worker_name(build["sha"], build.get("slot")))
    env = profile(next_job, build)
    require(env == worker_environment(previous, next_job["Name"][1:], build),
            "candidate does not preserve the active worker environment")
    require(next_job["HostConfig"]["RestartPolicy"]["Name"] == "no"
            and next_job["State"]["Status"] in ("created", "exited")
            and next_job["State"]["ExitCode"] == 0 and not next_job["State"]["OOMKilled"],
            "candidate not parked cleanly")
    return next_job


def preflight(source, item):
    """Require the parked worker to be ready before the first Web switch."""
    require(not os.path.lexists("/etc/xz-ha/worker.json"), "guarded worker replacement needs coordinated staging")
    builds = releases(item, source["jobs"]["worker"])
    previous = inspect(identity(MARK))
    profile(previous, releases(source)[source["jobs"]["worker"]])
    prepared(builds[item["jobs"]["worker"]], previous)
    if reader_changed(source, item):
        parked_reader(builds[item["jobs"]["reader"]])
    return True


def stage(item):
    """Create a stopped worker from the running worker's environment, never Compose."""
    if os.path.lexists("/etc/xz-ha/worker.json"):
        return verify(item)
    with exclusive():
        job = inspect(identity(MARK))
        builds = releases(item, revision(job))
        bridge(OLD)
        live = Journal(ROOT).read()["live"] if item.get("catalog_sha256") else item
        active = owners(releases(live)[live["jobs"]["reader"]])
        require(active is not None and active["Id"] == job["Id"]
                and job["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped",
                "worker owner changed")
        current = builds[revision(job)]
        if item.get("catalog_sha256"):
            current = releases(live)[live["jobs"]["worker"]]
            if reader_changed(live, item):
                stage_reader(builds[item["jobs"]["reader"]])
        healthy(job, current)
        postgres(True)
        build = builds[item["jobs"]["worker"]]
        if build == current:
            return verify(item)
        image_check(build)
        name = worker_name(build["sha"], build.get("slot"))
        if not docker("ps", "-aq", "--filter", "name=^/" + name + "$"):
            env = worker_environment(job, name, build)
            pin = build.get("catalog_sha256")
            mail = deployment.directory(pin, "worker") if pin else MAIL[OLD]
            require(all(re.fullmatch("[A-Za-z_][A-Za-z_0-9]*", k)
                        and not any(c in v for c in "\r\n\0") for k, v in env.items()),
                    "unsafe worker environment encoding")
            # Do not put secrets in CLI arguments, files or logs.
            data = "".join(f"{k}={v}\n" for k, v in container_env(env).items()).encode()
            prices = []
            for dst, path in price_mounts(env, build.get("billing_sha256")).items():
                prices.extend(["--mount", f"type=bind,src={path},dst={dst},readonly"])
            docker("create", "--name", name, "--pull=never", "--restart=no",
                   "--network", NETWORK, "--ip", ADDRESS,
                   "--cap-drop=ALL", "--security-opt=no-new-privileges:true",
                   "--env-file", "/dev/stdin", "--tmpfs", "/run/background:mode=0700,size=1m",
                   "--mount", f"type=bind,src={DATA[OLD]},dst=/data",
                   "--mount", f"type=bind,src={mail},dst=/run/starlace-email,readonly",
                   *prices,
                   "--health-cmd", "test -s /run/background/ready", "--health-interval=5s",
                   "--health-timeout=3s", "--health-retries=3", "--health-start-period=30s",
                   "--log-driver=json-file", "--log-opt=max-size=20m", "--log-opt=max-file=3",
                   build["image"], data=data, timeout=90)
        prepared(build, job)
        return True


def stopped(cid):
    d = inspect(cid)
    s = d["State"]
    require(not s["Running"] and s["Status"] == "exited" and s["ExitCode"] == 0
            and not s["OOMKilled"] and not s["Pid"]
            and d["HostConfig"]["RestartPolicy"]["Name"] == "no",
            "previous worker did not drain cleanly")
    return d


def publish(previous, current, directory):
    require(identity(MARK) == previous and re.fullmatch("[0-9a-f]{64}", current),
            "worker identity changed")
    with tempfile.NamedTemporaryFile(mode="w", dir=MARK.parent, delete=False) as tmp:
        tmp.write(current)
        tmp.flush()
        os.fsync(tmp.fileno())
    os.replace(tmp.name, MARK)
    os.fsync(directory)


def handoff(source, item):
    """Re-enter after a lost acknowledgement only when identities prove the phase."""
    if (source["jobs"]["worker"] == item["jobs"]["worker"] and
            source.get("catalog_sha256") == item.get("catalog_sha256")):
        return verify(item)
    require(not os.path.lexists("/etc/xz-ha/worker.json"), "controlled worker cannot use legacy handoff")
    with exclusive() as directory:
        builds = releases(item, source["jobs"]["worker"])
        require(approved(key(source)) == source, "unapproved worker predecessor")
        bridge(OLD)
        old = releases(source)[source["jobs"]["worker"]]
        new = builds[item["jobs"]["worker"]]
        reader = releases(source)[source["jobs"]["reader"]]
        successor = builds[item["jobs"]["reader"]]
        previous = inspect(worker_name(old["sha"],old.get("slot")))
        profile(previous, old)
        target = inspect(worker_name(new["sha"],new.get("slot")))
        profile(target, new)
        marker = identity(MARK)
        if marker == target["Id"]:
            if reader_changed(source, item):
                handoff_reader(reader, successor)
            return verify(item)
        owner = owners(reader)
        require(marker == previous["Id"], "unexpected worker predecessor")
        if owner and owner["Id"] == previous["Id"]:
            verify(source)
            if reader_changed(source, item):
                parked_reader(successor)
            image_check(new)
            target = prepared(new, previous)
            docker("update", "--restart=no", previous["Id"])
            # Docker waits indefinitely. A launcher timeout never sends SIGKILL.
            docker("stop", "--timeout=-1", previous["Id"], timeout=600)
        previous = stopped(previous["Id"])
        owner = owners(reader)
        if owner is None:
            target = prepared(new, previous)
            postgres(False)
            docker("start", target["Id"], timeout=90)
        else:
            require(owner["Id"] == target["Id"]
                    and env_of(owner) == worker_environment(previous, owner["Name"][1:], new),
                    "unrecognized worker after interruption")
        for _ in range(60):
            current = inspect(target["Id"])
            require(current["State"]["Running"], "new worker exited")
            if current["State"]["Health"]["Status"] == "healthy":
                healthy(current, new)
                postgres(True)
                break
            time.sleep(1)
        else:
            raise Unsafe("new worker readiness timeout")
        docker("update", "--restart=unless-stopped", current["Id"])
        active = owners(reader)
        require(active and active["Id"] == current["Id"], "new worker is not the sole owner")
        healthy(active, new)
        postgres(True)
        publish(marker, current["Id"], directory)
        if reader_changed(source, item):
            handoff_reader(reader, successor)
        return verify(item)


if __name__ == "__main__":
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    parser = argparse.ArgumentParser(description="Old-host worker checks under release lock")
    parser.add_argument("action", choices=("verify", "stage"))
    parser.add_argument("approval")
    args = parser.parse_args()
    action = verify if args.action == "verify" else stage
    print(action(approved(args.approval)))
