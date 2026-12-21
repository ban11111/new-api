"""Single-owner worker on vps-1. Called under the existing rollout locks."""
import json
import re
import subprocess
import time
from pathlib import Path

from controller import require, target
from node import ROOT, SOCKET, control, docker, identity, run
from stage import worker

STATE = Path("/var/lib/xingzhi-release")
ENABLED = STATE / "background-enabled"
LEGACY = "xingzhi-gateway-1"


def spec(config, release):
    gateway = config["services"]["gateway"]
    env = gateway["environment"]
    pools = [int(env[key]) for key in ("SQL_MAX_OPEN_CONNS", "REDIS_POOL_SIZE")]
    definition = worker(config, release, 0, *pools)
    job = definition["services"]["worker"]
    require(gateway["networks"] == {"default": {"ipv4_address": "172.30.43.2"}}, "worker IP changed")
    require(env.get("BATCH_UPDATE_ENABLED") != "true", "batch mode incompatible")
    # The serving primary owns the Sixoner read API and upstream timer.
    job["environment"] = {
        key: value for key, value in env.items()
        if not key.startswith("SIXONER_") and key != "GENERATION_CONTROL_DIR"
    }
    name = "xingzhi-background-" + release["sha"][:12]
    job["environment"].update(NODE_NAME=name, NODE_TYPE="worker", ENABLE_PPROF="false")
    job.pop("ports")
    job.update(
        networks=gateway["networks"], container_name=name,
        tmpfs=["/run/background:mode=0700,size=1m"],
        healthcheck=dict(test=["CMD-SHELL", "test -s /run/background/ready"],
                         interval="5s", timeout="3s", retries=3, start_period="30s"),
    )
    return definition


def inspect(name):
    return json.loads(docker("inspect", name))[0]


def worker_definition(release):
    config = docker("compose", "--project-directory", str(ROOT), "config", "--format", "json")
    return spec(json.loads(config), release)


def prepare(release):
    route = control(SOCKET)
    require(route["active"] == release["ports"][0] and not route["withdrawn"], "primary changed")
    web = identity(target(release, 0))
    require(web["State"]["Health"]["Status"] == "healthy", "primary unhealthy")
    definition = worker_definition(release)
    job = definition["services"]["worker"]
    name = job["container_name"]
    if not docker("ps", "-aq", "--filter", "name=^/" + name + "$"):
        subprocess.run(
            ["docker", "compose", "-p", name, "-f", "-", "create", "--no-recreate",
             "--pull", "never", "--no-build", "worker"],
            input=json.dumps(definition).replace("$", "$$"), text=True, check=True, cwd=ROOT,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=90,
        )
    return verify_job(job, web["Image"])


def verify_job(job, image):
    info = inspect(job["container_name"])
    require(info["Image"] == image and not info["HostConfig"]["PortBindings"],
            "unexpected background image or ports")
    env = dict(pair.split("=", 1) for pair in info["Config"]["Env"])
    require(all(env.get(k) == str(v) for k, v in job["environment"].items() if v is not None)
            and not any(k.startswith("SIXONER_") for k in env), "worker environment drift")
    for volume in job["volumes"]:
        require(any(m["Source"] == volume["source"] and m["Destination"] == volume["target"]
                    and m["RW"] != bool(volume.get("read_only")) for m in info["Mounts"]),
                "worker mount drift")
    return info


def verify(release, info):
    require(info["State"]["Running"], "worker not running")
    pid = info["State"]["Pid"]
    path = Path(f"/proc/{pid}/root/run/background")
    require(pid > 1 and info["State"]["Health"]["Status"] == "healthy", "worker unhealthy")
    require((path / "ready").read_text() == release["version"]
            and time.time() - (path / "ready").stat().st_mtime < 30, "stale worker")
    require(run("sha256sum", f"/proc/{pid}/exe").split()[0] == release["digest"], "worker checksum")
    review = path / "review"
    if review.exists() and time.time() - review.stat().st_mtime > 15:
        raise RuntimeError("worker has unconfirmed deliveries")
    require(inspect(info["Id"])["State"]["Pid"] == pid, "worker restarted")


def reconcile(release):
    # A rollback to a pre-worker image must never start another HTTP master.
    floor = ENABLED.read_text().strip()
    require(re.fullmatch("[a-f0-9]{40}", floor), "missing worker baseline")
    run("git", "-C", str(STATE / "main.git"), "merge-base", "--is-ancestor", floor, release["sha"])
    require(json.loads((STATE / "approved" / release["sha"]).read_text()) == release,
            "worker release unapproved")
    require(not inspect(LEGACY)["State"]["Running"], "legacy master still active")
    info = prepare(release)
    owners = docker("ps", "--no-trunc", "-q", "--filter", "name=^/xingzhi-background-").split()
    require(len(owners) <= 1, "multiple background workers")
    if owners == [info["Id"]]:
        verify(release, info)
        return
    require(info["State"]["Status"] in ("created", "exited"), "unexpected worker state")
    if owners:
        old = inspect(owners[0])
        require(old["Config"]["Labels"].get("com.docker.compose.service") == "worker"
                and "NODE_TYPE=worker" in old["Config"]["Env"], "unknown owner")
        docker("update", "--restart=no", old["Id"])
        subprocess.run(["docker", "stop", "--timeout=-1", old["Id"]], check=True, timeout=600)
        stopped = inspect(old["Id"])["State"]
        require(not stopped["Running"] and stopped["ExitCode"] == 0, "unconfirmed drain")
    docker("start", info["Id"])
    for _ in range(60):
        active = inspect(info["Id"])
        require(active["State"]["Running"], "worker exited")
        if active["State"]["Health"]["Status"] == "healthy":
            verify(release, active)
            docker("update", "--restart=unless-stopped", info["Id"])
            return
        time.sleep(1)
    raise RuntimeError("worker readiness timeout")
