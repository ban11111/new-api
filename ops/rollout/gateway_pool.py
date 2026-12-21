"""Dedicated gateway addresses. No firewall, HBA or routing mutations."""

import contextlib
import fcntl
import json
import os
import re
import subprocess
import tempfile
import time
from pathlib import Path
from urllib.parse import parse_qs, unquote, urlsplit

from controller import require, target
from node import ROOT, docker, identity
from traffic import Unsafe

# Address allocation only. The bridge is the trust boundary. Leave low
# addresses for infrastructure, including the background and payment services.
POOL = tuple(f"172.30.43.{n}" for n in range(20, 255))
STATE = Path("/var/lib/xingzhi-release")
NETWORK = "xingzhi_default"
HOST = "10.79.43.1"


def occupied():
    state = json.loads((STATE / "journal.json").read_text())
    require(not state["frozen"] and not state["running"], "release not stable")
    protected = [state["live"], state.get("previous"), state.get("pending"), *state["retired"]]
    network = json.loads(docker("network", "inspect", NETWORK))[0]
    require(network["Options"].get("com.docker.network.bridge.name") == "br-xingzhi",
            "unexpected gateway bridge")
    require([c.get("Subnet") for c in network["IPAM"]["Config"]] == ["172.30.43.0/24"],
            "unexpected gateway subnet")
    used = {c["IPv4Address"].split("/")[0] for c in network["Containers"].values()}
    used.update(item["primary_ip"] for item in protected if item and not item.get("baseline"))
    # Docker releases an endpoint on stop, but retains the requested address
    # on a stopped rollback container and on a created, not-yet-started worker.
    ids = docker("ps", "-aq", "--no-trunc", "--filter", "network=" + NETWORK).split()
    require(ids, "empty gateway inventory")
    rows = docker("inspect", "-f", "{{json .NetworkSettings.Networks.xingzhi_default}}", *ids)
    require(len(rows.splitlines()) == len(ids), "incomplete gateway inventory")
    for line in rows.splitlines():
        endpoint = json.loads(line)
        require(endpoint is not None, "gateway inventory changed")
        used.add((endpoint.get("IPAMConfig") or {}).get("IPv4Address"))
        used.add(endpoint.get("IPAddress"))
    return used


def check_services(pid, address, env):
    # Use host clients in the temporary namespace. No mounts, secrets in
    # argv, application startup, migrations, or writes to either service.
    prefix = ["nsenter", "-t", str(pid), "-n", "--"]
    for key, db, user, tls in (("SQL_DSN", "new_api", "new_api", "disable"),
                                ("FDE_REPORT_DSN", "fde", "fde_dashboard", "require"),
                                ("REDIS_CONN_STRING", "0", None, None)):
        url = urlsplit(env[key])
        require(url.hostname == HOST and url.path == "/" + db and url.password
                and (url.username or None) == user, "unexpected " + key + " target")
        params = {"PATH": "/usr/bin:/bin", "HOME": "/nonexistent"}
        if user:
            require(url.scheme in ("postgres", "postgresql") and url.port == 5432
                    and parse_qs(url.query).get("sslmode") == [tls], "unexpected SQL transport")
            params.update(PGHOST=HOST, PGPORT="5432", PGDATABASE=db, PGUSER=user,
                          PGSSLMODE=tls, PGPASSWORD=unquote(url.password), PGCONNECT_TIMEOUT="3")
            cmd = ["psql", "-XAtqw", "-c", "SELECT inet_client_addr()"]
            expected = address
        else:
            require(url.scheme == "redis" and url.port == 6379, "unexpected Redis transport")
            params["REDISCLI_AUTH"] = unquote(url.password)
            cmd = ["redis-cli", "-h", HOST, "-p", "6379", "--raw", "PING"]
            expected = "PONG"
        try:
            result = subprocess.run(prefix + cmd, env=params, capture_output=True,
                                    text=True, timeout=5, stdin=subprocess.DEVNULL)
        except subprocess.TimeoutExpired:
            raise Unsafe(f"{address} {key} preflight timeout") from None
        require(result.returncode == 0 and result.stdout.strip() == expected
                and not result.stderr.strip(), f"{address} {key} preflight failed")


def probe(address, image, env):
    require(address in POOL, "invalid gateway allocation")
    cid = docker("run", "--detach", "--rm", "--pull=never", "--network", NETWORK,
                 "--ip", address, "--read-only", "--cap-drop=ALL",
                 "--security-opt=no-new-privileges", "--entrypoint", "/bin/sleep", image, "45")
    try:
        pid, actual = docker("inspect", "-f",
                             "{{.State.Pid}} {{.NetworkSettings.Networks.xingzhi_default.IPAddress}}",
                             cid).split()
        require(actual == address and int(pid) > 1, "wrong probe endpoint")
        check_services(pid, address, env)
    finally:
        docker("stop", "--time", "2", cid)


@contextlib.contextmanager
def reservations(*, read_only=False):
    # Also held through compose create, closing the selection/staging race.
    with (STATE / "gateway-address.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        path = STATE / "gateway-address.json"
        leases = json.loads(path.read_text()) if path.exists() else {}
        now = time.time()
        leases = {ip: entry for ip, entry in leases.items() if entry["until"] > now}
        yield leases
        if read_only:
            return
        with tempfile.NamedTemporaryFile(mode="w", dir=STATE, delete=False) as f:
            json.dump(leases, f)
            f.flush()
            os.fsync(f.fileno())
        os.replace(f.name, path)


def select(sha, check_only=False):
    require(re.fullmatch("[a-f0-9]{40}", sha), "invalid candidate revision")
    require((ROOT / "Caddyfile").exists(), "address selection requires primary")
    with reservations(read_only=check_only) as leases:
        state = json.loads((STATE / "journal.json").read_text())
        require(not state["frozen"] and not state["running"], "release not stable")
        live = state["live"]
        info = identity(target(live, 0))
        require(info["State"]["Health"]["Status"] == "healthy", "unhealthy primary")
        env = dict(pair.split("=", 1) for pair in info["Config"]["Env"])
        used = occupied()
        choices = [ip for ip in POOL if leases.get(ip, {}).get("sha") == sha]
        choices = choices or [ip for ip in POOL if ip not in leases and ip not in used]
        require(choices and choices[0] not in used, "no free gateway address")
        address = choices[0]
        probe(address, info["Image"], env)
        if not check_only:
            leases[address] = {"sha": sha, "until": int(time.time()) + 1800}
        return address


@contextlib.contextmanager
def staging_address(release, service):
    ip = release["primary_ip"]
    with reservations() as leases:
        require(ip in POOL and leases.get(ip, {}).get("sha") == release["sha"],
                "missing or expired gateway address reservation")
        require(ip not in occupied(), "gateway address already occupied")
        probe(ip, service["image"], service["environment"])
        yield
        del leases[ip]
