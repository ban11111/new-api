"""Operations on one Linux host. Invoked over SSH, never via a public listener."""

import contextlib
import hashlib
import http.client
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import traceback
from pathlib import Path

from traffic import PROBES, Throttled, LocalSocket, Unhealthy, Unsafe, control, status

from controller import require, validate

ROOT = Path("/opt/xingzhi")
SOCKET = "/var/lib/generation-router/control.sock"


def run(*args):
    return subprocess.check_output(
        args, text=True, timeout=60, stderr=subprocess.DEVNULL
    ).strip()


def docker(*args):
    return run("docker", *args)


def identity(item, *, archived=False):
    validate(item)
    port = item["port"]
    require(port in item["ports"], "unrecognized port")
    primary = (ROOT / "Caddyfile").exists()
    require(port == item["ports"][0 if primary else 1], "port belongs to peer")
    if item.get("baseline"):
        require(item["ports"] == [22000, 22001], "invalid bootstrap port")
        info = json.loads(docker("inspect", "xingzhi-gateway-1"))[0]
        labels = info["Config"]["Labels"]
        require(
            labels["org.opencontainers.image.revision"] == item["sha"]
            and labels["org.opencontainers.image.version"] == item["version"]
            and (archived or info["State"]["Running"]),
            "legacy generation changed",
        )
        return info
    name = "xingzhi-release-" + str(port)
    info = json.loads(docker("inspect", name))[0]
    if primary:
        require(
            info["NetworkSettings"]["Networks"]["xingzhi_default"]["IPAMConfig"][
                "IPv4Address"
            ]
            == item["primary_ip"],
            "wrong worker IP",
        )
    labels = info["Config"]["Labels"]
    env = dict(pair.split("=", 1) for pair in info["Config"]["Env"] if "=" in pair)
    require(
        labels["org.opencontainers.image.revision"] == item["sha"]
        and labels["org.opencontainers.image.version"] == item["version"]
        and env.get("NODE_TYPE") == "slave"
        and env.get("NODE_NAME") == name
        and env.get("GENERATION_CONTROL_DIR") == "/run/generation"
        and info["HostConfig"]["PortBindings"]["3000/tcp"]
        == [{"HostIp": "127.0.0.1", "HostPort": str(port)}],
        "container identity",
    )
    return info


def pools(info):
    env = dict(pair.split("=", 1) for pair in info["Config"]["Env"] if "=" in pair)
    sql = int(env["SQL_MAX_OPEN_CONNS"])
    redis = int(env["REDIS_POOL_SIZE"])
    require(sql > 0 and redis > 0, "unbounded connection pool")
    return {"sql": sql * (2 if env.get("LOG_SQL_DSN") else 1), "redis": redis}


def warm(item, *, standby=False):
    info = identity(item)
    if info["State"]["Running"]:
        return
    require(
        info["State"]["Status"] in ("created", "exited"), "unexpected candidate state"
    )
    require(
        info["HostConfig"]["Tmpfs"]["/run/generation"], "private control tmpfs required"
    )
    require(control(SOCKET)["active"] != item["port"], "cannot prepare active port")
    docker("start", info["Id"])
    for _ in range(30):
        try:
            if status(item["port"]) == item["version"]:
                if not standby:
                    docker("update", "--restart=unless-stopped", info["Id"])
                return
        except (Unhealthy, OSError):
            pass
        time.sleep(1)
    raise Unsafe("warmup failed")


def publish(item, root=Path(SOCKET).parent):
    # Only a previously verified, approval-bound asset can enter this public tree.
    validate(item)
    for path, expected in item["assets"].items():
        dest = root / path[1:]
        dest.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        if not dest.exists():
            conn = http.client.HTTPConnection("127.0.0.1", item["port"], timeout=10)
            with tempfile.NamedTemporaryFile(dir=root) as tmp:
                try:
                    conn.request("GET", path, headers={"Host": "starlace-ai.com"})
                    response = conn.getresponse()
                    require(response.status == 200, "asset unavailable")
                    shutil.copyfileobj(response, tmp)
                    tmp.flush()
                    tmp.seek(0)
                    require(
                        hashlib.file_digest(tmp, "sha256").hexdigest() == expected,
                        "invalid asset",
                    )
                    os.fsync(tmp.fileno())
                    os.link(tmp.name, dest)
                finally:
                    conn.close()
        with dest.open("rb") as f:
            require(
                hashlib.file_digest(f, "sha256").hexdigest() == expected,
                "asset collision",
            )


def check(item):
    info = identity(item)
    container = info["Id"]
    require(
        docker("exec", container, "sha256sum", "/new-api").split()[0] == item["digest"],
        "binary checksum mismatch",
    )
    for attempt in range(3):
        try:
            version = status(item["port"])
        except (Unhealthy, OSError):
            if attempt == 2:
                raise Unhealthy("repeated direct status failure")
            time.sleep(2)
            continue
        require(version == item["version"], "version mismatch")
        break
    for path, expected in item["assets"].items():
        conn = http.client.HTTPConnection("127.0.0.1", item["port"], timeout=10)
        try:
            conn.request("GET", path, headers={"Host": "starlace-ai.com"})
            response = conn.getresponse()
            require(
                response.status == 200
                and hashlib.file_digest(response, "sha256").hexdigest() == expected,
                "asset mismatch",
            )
        finally:
            conn.close()
    require(
        docker(
            "inspect",
            "-f",
            "{{.Id}}",
            "xingzhi-gateway-1"
            if item.get("baseline")
            else "xingzhi-release-" + str(item["port"]),
        )
        == container,
        "container replaced during check",
    )


def verify_baseline(item):
    require(item.get("baseline"), "missing bootstrap manifest")
    info = identity(item, archived=True)
    route = control(SOCKET)
    port = item["port"]
    require(not route["withdrawn"] and route["active"] != port, "baseline still active")
    require(docker("image", "inspect", "-f", "{{.Id}}", "xingzhi:" + item["version"])
            == info["Image"], "bootstrap image changed")
    state = info["State"]
    if (ROOT / "Caddyfile").exists():
        cold = Path("/var/lib/xingzhi-release/background-enabled").exists()
    else:
        receipt = ROOT / ".cold-baseline"
        cold = receipt.exists()
        if cold:
            require(receipt.read_text().strip() == info["Id"], "cold replica replaced")
    if not cold:
        require(state["Running"] and state["Health"]["Status"] == "healthy",
                "bootstrap unhealthy")
        return
    require(not route["requests"].get(str(port)), "baseline requests remain")
    require(not state["Running"] and state["Status"] in ("created", "exited")
            and state["ExitCode"] == 0 and not state["OOMKilled"]
            and info["HostConfig"]["RestartPolicy"]["Name"] == "no",
            "unsafe cold baseline")


def retire(item):
    if item.get("baseline"):
        # Keep the bootstrap manifest for retention. Only an operator can archive it.
        verify_baseline(item)
        return False
    port = item["port"]
    info = identity(item)
    route = control(SOCKET)
    require(route["active"] != port and not route["withdrawn"], "unsafe retirement")
    if route["requests"].get(str(port), 0):
        return False
    pid = info["State"]["Pid"]
    require(pid > 1 and info["State"]["Running"], "unknown active pid")
    con = LocalSocket(f"/proc/{pid}/root/run/generation/admission.sock")
    try:
        con.request("POST", "/retire")
        code = con.getresponse().status
        if code == 409:
            return False
        require(code == 204, "retirement not confirmed")
    finally:
        con.close()
    container = info["Id"]
    require(control(SOCKET)["active"] != port, "route changed")
    docker("update", "--restart=no", container)
    # No escalation to SIGKILL, including if the controller loses its SSH connection.
    docker("stop", "--timeout=-1", container)
    require(
        docker("inspect", "-f", "{{.State.Running}}", container) == "false",
        "still running",
    )
    return True


def sample(item):
    mem = Path("/proc/meminfo").read_text().split("MemAvailable:")[1].split()[0]
    counts = {"sql": 0, "redis": 0}
    ids = docker(
        "ps", "--filter", "name=^/xingzhi-(gateway-1|background-[0-9a-f]+|release-[0-9]+)$", "-q"
    ).split()
    require(bool(ids), "missing application inventory")
    containers = json.loads(docker("inspect", *ids))
    candidate = identity(item)
    if candidate["Id"] not in {c["Id"] for c in containers}:
        containers.append(candidate)
    for container in containers:
        if container["Name"].startswith("/xingzhi-background-"):
            counts["sql"] += 1  # dedicated session advisory lock
        for key, amount in pools(container).items():
            counts[key] += amount
    listeners = run("ss", "-H", "-ltn").splitlines()
    ports = {int(line.split()[3].rsplit(":", 1)[1]) for line in listeners}
    return dict(
        counts,
        cpu_milli=int(1000 * (len(os.sched_getaffinity(0)) - os.getloadavg()[0])),
        memory_mb=int(mem) // 1024,
        disk_mb=min(shutil.disk_usage(p).free for p in (ROOT, "/var/lib/docker"))
        // 1048576,
        ports=len(set(range(20000, 30000)) - ports),
    )


def handle(req):
    op = req["op"]
    if op == "control":
        return control(SOCKET, req["action"], **req["params"])
    if op == "probe":
        tag = req["tag"]
        if (ROOT / "Caddyfile").exists():
            return [status(3333, tag) for _ in range(PROBES)]
        pid = int(docker("inspect", "-f", "{{.State.Pid}}", "starlace-edge-proxy-1"))
        require(pid > 1, "missing Caddy")
        with contextlib.ExitStack() as stack:
            original = os.open("/proc/self/ns/net", os.O_RDONLY)
            stack.callback(os.close, original)
            net = os.open(f"/proc/{pid}/ns/net", os.O_RDONLY)
            stack.callback(os.close, net)
            os.setns(net, os.CLONE_NEWNET)
            stack.callback(os.setns, original, os.CLONE_NEWNET)
            return [status(3333, tag) for _ in range(PROBES)]
    if op == "standby":
        from retention import probe_standby
        return probe_standby(req["target"], req["baseline"])
    if op == "backups":
        from release_backup import rotate
        return rotate(req["keep"], req["obsolete"], req.get("plan"))
    if op == "reclaim":
        from retention import reclaim
        return reclaim(req["target"], req["keep"], req.get("plan"))
    if op == "publish":
        return publish(req["target"])
    if op == "check":
        return check(req["target"])
    if op == "retire":
        return retire(req["target"])
    if op == "sample":
        return sample(req["target"])
    if op == "warm":
        return warm(req["target"])
    raise Unsafe("unsupported operation")


def standby_diagnostic(exc):
    # Never include subprocess arguments, environment, response bodies or paths.
    if isinstance(exc, Unsafe) and str(exc) in {
        "standby in use", "unexpected standby policy", "standby tag changed",
        "standby worker not safely parked", "standby still draining",
        "standby did not exit cleanly", "unexpected background image or ports",
        "worker environment drift", "worker mount drift", "container identity",
        "wrong worker IP", "unexpected candidate state", "warmup failed",
        "binary checksum mismatch", "version mismatch", "asset mismatch",
        "baseline still active", "bootstrap image changed", "cold replica replaced",
        "bootstrap unhealthy", "baseline requests remain", "unsafe cold baseline",
        "unsafe retirement", "retirement not confirmed", "route changed",
    }:
        return str(exc)
    detail = type(exc).__name__
    if isinstance(exc, subprocess.CalledProcessError):
        detail += f" exit={exc.returncode}"
    elif isinstance(exc, OSError):
        detail += f" errno={exc.errno}"
    for frame, line in reversed(list(traceback.walk_tb(exc.__traceback__))):
        module = frame.f_globals.get("__name__")
        if module in {"__main__", "node", "retention", "background", "traffic"}:
            return f"{frame.f_code.co_name}:{line} {detail}"
    return detail


def respond(line):
    request = None
    try:
        request = json.loads(line)
        print(json.dumps({"result": handle(request)}))
    except Throttled:
        print(json.dumps({"throttled": True}))
    except Unhealthy:
        print(json.dumps({"unhealthy": True, "diagnostic": "direct health check failed"}))
    except (
        Unsafe,
        subprocess.SubprocessError,
        OSError,
        KeyError,
        ValueError,
        http.client.HTTPException,
    ) as exc:
        error = {"error": type(exc).__name__}
        if isinstance(request, dict) and request.get("op") == "standby":
            error["diagnostic"] = standby_diagnostic(exc)
        print(json.dumps(error))


if __name__ == "__main__":
    print(json.dumps({"locked": True}), flush=True)
    for line in sys.stdin:
        respond(line)
