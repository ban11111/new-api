"""Validate a parked production Worker. Never run the application or request a lease."""
from contextlib import ExitStack, contextmanager
import os
from pathlib import Path
import secrets
import socket
import sys
import tempfile

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import Journal, require
import trio_jobs as jobs
import trio_stage as stage
import trio_worker as worker
from trio_manifest import HOSTS, MAIN, ROOT, approved, key, trusted

FIELDS = set("""BATCH_UPDATE_ENABLED EMAIL_AUTH_DIR ENABLE_PPROF FDE_STRIPE_RECONCILE_LIVE
NODE_NAME NODE_TYPE PATH REDIS_POOL_SIZE SESSION_COOKIE_SECURE SESSION_COOKIE_TRUSTED_URL
SQL_MAX_IDLE_CONNS SQL_MAX_OPEN_CONNS STARLACE_CATALOG_SHA256 STARLACE_COMMERCE
STARLACE_COMMERCE_FLAG SYNC_FREQUENCY TEXT_ALERT_FILE TEXT_BILLING_SHADOW_DIR
TEXT_ROUTE_CATALOG TRUSTED_PROXIES""".split())


def pinned_worker(item):
    # A Web-only rollout keeps the earlier mandatory Worker approval.
    if item["jobs"]["worker"] == item["sha"]:
        require(item["mandatory"] is True, "missing mandatory Worker approval")
        return item
    matches = []
    for path in trusted(ROOT / "approved", directory=True).iterdir():
        if len(path.name) != 64 or any(c not in "0123456789abcdef" for c in path.name):
            continue
        release = approved(path.name)
        if (release["sha"] == release["jobs"]["worker"] == item["jobs"]["worker"]
                and release["mandatory"] is True
                and all(release[k] == item[k] for k in ("catalog_sha256", "billing_sha256", "routes_sha256"))):
            matches.append(release)
    require(len(matches) == 1, "missing or ambiguous pinned Worker approval")
    return matches[0]


def trial(node, identifier, template):
    with parked(node, identifier, template):
        return True


@contextmanager
def parked(node, identifier, template, *, keep=None):
    require(node in MAIN and not os.path.lexists(worker.MARKER), "wrong worker phase")
    item = approved(identifier)
    require(set(template) == FIELDS and template["NODE_TYPE"] == "worker"
            and template["STARLACE_CATALOG_SHA256"] == item["catalog_sha256"],
            "invalid Worker template")
    item = pinned_worker(item)
    identifier = key(item)
    require(stage.run("findmnt", "-no", "FSTYPE", "/run") == "tmpfs", "volatile storage required")
    port = 20000 + secrets.randbelow(10000)
    require(port not in item["ports"].values(), "probe slot conflict")
    name = "xingzhi-ha-worker-" + item["sha"][:12]
    require(not stage.docker("ps", "-aq", "--filter", "name=^/" + name + "$"), "worker exists")
    with ExitStack() as stack:
        for directory in (worker.SOCKET, worker.LOCAL):
            directory.mkdir(mode=0o700)
            stack.callback(directory.rmdir)
        sock = stack.enter_context(socket.socket(socket.AF_UNIX))
        path = worker.SOCKET / ".s.PGSQL.15432"
        sock.bind(str(path))
        stack.callback(path.unlink)
        path.chmod(0o600)
        # No listener: even accidental startup cannot reach PostgreSQL.
        private = worker.LOCAL / (item["catalog_sha256"] + ".json")
        stack.callback(private.unlink, missing_ok=True)
        address = stage.reserve(node, item["sha"], port)
        try:
            cfg = worker.prepare(identifier, node, address, port, template)
            d = stage.inspect(cfg["id"])
            require(d["State"]["Status"] == "created" and not d["State"]["Running"]
                    and not d["State"]["Pid"] and d["RestartCount"] == 0, "unexpected activation")
            yield cfg
            current = stage.inspect(cfg["id"])
            require(current["State"]["Status"] == "created" and not current["State"]["Pid"]
                    and current["RestartCount"] == 0, "candidate changed during trial")
        finally:
            cid = stage.docker("ps", "-aq", "--no-trunc", "--filter", "name=^/" + name + "$")
            if cid and (keep is None or keep != [cid]):
                d = stage.inspect(cid)
                require(d["State"]["Status"] == "created" and not d["State"]["Running"]
                        and d["Image"] == item["image"] and d["Name"] == "/" + name
                        and d["HostConfig"]["RestartPolicy"]["Name"] == "no"
                        and d["NetworkSettings"]["Networks"][stage.NETWORK]["IPAMConfig"]["IPv4Address"] == address,
                        "ambiguous trial container")
                stage.docker("rm", cid)
            with stage.reservations(node) as leases:
                lease = leases.get(address)
                if lease and lease["sha"] == item["sha"] and lease["port"] == port:
                    del leases[address]


def run():
    from trio_release import Controller, Fleet
    require(os.geteuid() == 0 and trusted(ROOT / "host").read_text().strip() == jobs.OLD,
            "coordinator only")
    os.umask(0o077)
    ctl = Controller(ROOT, Fleet(), jobs)
    with ctl.journal.lock():
        state = ctl.state = ctl.journal.read()
        item = state["live"]
        require(not any(state.get(k) for k in ("pending", "running", "trial", "retired", "frozen",
                    "behind", "interrupted", "offline", "auto_aux")) and state["rollback_verified"] == key(item),
                "idle and rollback-verified state required")
        ctl.fleet.guard(item, latest=False)
        with ctl.fleet.locks(HOSTS) as peers:
            ctl.verify(item, peers)
            current = stage.inspect(jobs.identity(jobs.MARK))
            template = stage.container_env(stage.env_of(current))
            require(set(template) == FIELDS, "unapproved template")
            peer, = [node for node in MAIN if node != jobs.OLD]
            with parked(jobs.OLD, key(item), template) as local:
                require(peers[peer].call("worker_trial", id=key(item), template=template) is True,
                        "peer trial failed")
                require(stage.inspect(local["id"])["State"]["Status"] == "created", "local candidate changed")
                jobs.verify(item)
                print("both candidates verified, remote removed, legacy owner intact", flush=True)
            require(not stage.docker("ps", "-aq", "--no-trunc", "--filter", "id=" + local["id"]),
                    "local candidate still exists")
            ctl.verify(item, peers)
            require(stage.inspect(current["Id"])["State"]["Pid"] == current["State"]["Pid"], "owner changed")


if __name__ == "__main__":
    run()
