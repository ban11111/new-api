"""Root-only supervisor. The container receives no Docker or quorum credentials."""
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time
from urllib.parse import parse_qsl, urlencode, urlsplit

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    sys.path.append("/opt/xz-ha")

from controller import require
import trio_catalog as catalog
import trio_jobs as jobs
from trio_manifest import MAIN, ROOT, approved, trusted
from trio_stage import ensure_slot, occupied, reservations, source
from trio_stage import DATA, NETWORK, container_env, docker, endpoints, image_check, inspect, pool, price_mounts

SOCKET = Path("/run/xz-worker-pg")
LOCAL = Path("/run/xz-worker-env")
MARKER = Path("/etc/xz-ha/worker.json")


def local_env(node, env):
    require(node in MAIN, "ineligible worker")
    list(endpoints(node, env))
    sql = urlsplit(env["SQL_DSN"])
    credentials, _, _ = sql.netloc.rpartition("@")
    params = dict(parse_qsl(sql.query, strict_parsing=True))
    require(credentials and params["sslmode"] == "disable", "unexpected local DB configuration")
    params.update(host=str(SOCKET), port="15432")
    dsn = sql._replace(netloc=credentials + "@", query=urlencode(params)).geturl()
    return catalog.encode(dict(env, SQL_DSN=dsn))


def local_mounts(node, pin, container):
    catalog.check_pin(pin)
    private = trusted(LOCAL, directory=True) / (pin + ".json")
    require(trusted(private).read_bytes() == local_env(node, catalog.environment(pin, "worker")),
            "untrusted worker local DSN")
    sock = trusted(SOCKET, directory=True) / ".s.PGSQL.15432"
    require(sock.is_socket() and sock.resolve() == sock and sock.stat().st_uid == 0
            and not sock.stat().st_mode & 0o077, "missing private database socket")
    source = catalog.MOUNT + "/environment.json"
    if container["State"]["Running"]:
        root = Path("/proc", str(container["State"]["Pid"]), "root")
        require((root / source[1:]).samefile(private) and (root / str(sock)[1:]).samefile(sock),
                "stale Worker SQL mount")
    return {(str(private), source, False), (str(SOCKET), str(SOCKET), False)}


def binding(node, item):
    require(node in MAIN and trusted(ROOT / "host").read_text().strip() == node
            and item["jobs"]["worker"] == item["sha"] and item["mandatory"] is True,
            "unapproved Worker host or build")
    pin = item["catalog_sha256"]
    catalog.check_pin(pin)
    image_check(item)
    path = LOCAL / (pin + ".json")
    catalog.persist(path, local_env(node, catalog.environment(pin, "worker")))
    return path


def prepare(identifier, node, address, port, template):
    item = approved(identifier)
    require(node in MAIN and port not in item["ports"].values() and address != item["ips"][node],
            "dedicated Worker slot required")
    with reservations(node) as leases:
        lease = leases.get(address, {})
        require(lease.get("sha") == item["sha"] and lease.get("port") == port
                and lease.get("source") == source(node)["Id"] and address not in occupied(node)
                and lease.get("until", 0) > time.time(), "invalid Worker address reservation")
        ensure_slot(port)
        cfg = create(identifier, node, address, template)
        del leases[address]
        return cfg


def create(identifier, node, address, template):
    # Called only with the release lock held and a pre-reserved address.
    item = approved(identifier)
    private = binding(node, item)
    require(address in pool(node) and address != item["ips"][node], "unreserved job endpoint")
    require(not any(k in template for k in catalog.SECRETS | catalog.SETTINGS)
            and template.get("NODE_TYPE") == "worker" and template.get("EMAIL_AUTH_DIR") == catalog.MOUNT
            and template.get("STARLACE_CATALOG_SHA256") == item["catalog_sha256"],
            "unexpected raw Worker credentials or role")
    name = "xingzhi-ha-worker-" + item["sha"][:12]
    env = dict(template, NODE_NAME=name)
    require(all(re.fullmatch("[A-Za-z_][A-Za-z_0-9]*", k) and not any(c in v for c in "\n\r\0")
                for k, v in env.items()), "invalid environment")
    data = "".join(f"{k}={v}\n" for k, v in container_env(env).items()).encode()
    paths = {catalog.MOUNT: catalog.directory(item["catalog_sha256"], "worker"),
             catalog.MOUNT + "/environment.json": private, str(SOCKET): SOCKET,
             **price_mounts(env, item["billing_sha256"])}
    mounts = []
    for dst, src in paths.items():
        mounts.extend(["--mount", f"type=bind,src={src},dst={dst},readonly"])
    cid = docker("create", "--name", name, "--pull=never", "--restart=no",
                 "--network", NETWORK, "--ip", address, "--cap-drop=ALL",
                 "--security-opt=no-new-privileges:true", "--env-file", "/dev/stdin",
                 "--tmpfs", "/run/background:mode=0700,size=1m",
                 "--mount", f"type=bind,src={DATA[node]},dst=/data", *mounts,
                 "--health-cmd", "test -s /run/background/ready", "--health-interval=5s",
                 "--health-timeout=3s", "--health-retries=3", "--health-start-period=30s",
                 "--log-driver=json-file", "--log-opt=max-size=20m", "--log-opt=max-file=3",
                 item["image"], data=data, timeout=90)
    cfg = dict(host=node, id=cid, ip=address, release=identifier)
    jobs.profile(inspect(cid), item, controlled=cfg)
    return cfg


def drain(cid):
    # A hung job must hold the handover, including during supervisor shutdown.
    docker("stop", "--timeout=-1", cid, timeout=None)
    jobs.stopped(cid)


def verify_running(job, item):
    # The coordinator may verify a pinned Web-only rollout, never move a Worker
    # from the old node after a promotion on the other candidate.
    cfg = json.loads(trusted(MARKER).read_bytes())
    build = approved(cfg["release"])
    require(cfg["host"] == jobs.OLD and cfg["id"] == job["Id"] and cfg["ip"] in pool(jobs.OLD)
            and build["sha"] == item["jobs"]["worker"] and build["jobs"]["worker"] == build["sha"]
            and build["catalog_sha256"] == item["catalog_sha256"]
            and build["billing_sha256"] == item["billing_sha256"], "wrong controlled Worker owner or release")
    jobs.run("systemctl", "is-active", "--quiet", "xz-worker.service")
    jobs.healthy(job, build, controlled=cfg)
    jobs.guarded_lock(jobs.OLD, True)
    jobs.run("systemctl", "is-active", "--quiet", "xz-worker.service")
    return True


def verify_parked(cfg, item):
    """Use the same start barrier before qualification and at actual takeover."""
    job = inspect(cfg["id"])
    state = job["State"]
    require(state["Status"] in ("created", "exited") and not state["Running"] and not state["Pid"]
            and state["ExitCode"] == 0 and not state["OOMKilled"] and not state.get("Error")
            and job.get("RestartCount") == 0, "unusable standby Worker")
    jobs.profile(job, item, controlled=cfg)


def supervise():
    from pre_promote import authorize
    from worker_guard import primary
    from legacy_guard import inspect_host
    stopping = False

    def stop(*_):
        nonlocal stopping
        stopping = True

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    cfg = json.loads(trusted(MARKER).read_bytes())
    cid, node = cfg["id"], cfg["host"]
    from trio_pair import verify_enrollment
    verify_enrollment(cfg)
    require(re.fullmatch("[0-9a-f]{64}", cid) and node in MAIN and cfg["ip"] in pool(node),
            "invalid job identity")
    item = approved(cfg["release"])
    binding(node, item)
    owner = inspect(cid)
    require(owner["Id"] == cid and owner["HostConfig"]["RestartPolicy"]["Name"] == "no"
            and owner["Name"] == "/xingzhi-ha-worker-" + item["sha"][:12], "unexpected container")
    active = owner["State"]["Running"]
    started = time.monotonic()
    try:
        while not stopping:
            try:
                permitted = primary(node) and authorize("xz", node, "worker") and primary(node)
            except (OSError, ValueError):
                permitted = False
            if not permitted and active:
                drain(cid)
                active = False
            elif permitted and not active:
                require(not inspect_host(), "old independent start path detected")
                verify_parked(cfg, item)
                # Database and mount checks may block. Recheck ownership and SIGTERM
                # after they finish, immediately before issuing Docker's start.
                jobs.guarded_lock(node, False)
                if not stopping and primary(node) and authorize("xz", node, "worker") and primary(node) and not stopping:
                    active = True
                    started = time.monotonic()
                    docker("start", cid)
            elif active:
                job = inspect(cid)
                require(job["State"]["Running"], "guarded worker exited")
                if job["State"]["Health"]["Status"] == "healthy":
                    jobs.healthy(job, item, controlled=cfg)
                    jobs.guarded_lock(node, True)
                else:
                    require(time.monotonic() - started < 45, "Worker not healthy")
            time.sleep(1)
    finally:
        if active:
            drain(cid)


if __name__ == "__main__":
    require(sys.argv[1:] == ["supervise"] and os.geteuid() == 0, "invalid command")
    supervise()
