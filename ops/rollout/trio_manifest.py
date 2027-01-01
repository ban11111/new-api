"""Machine identities are independent of the active generation and of ingress order."""
import hashlib
import ipaddress
import json
import os
import re
import stat
from pathlib import Path

from controller import require, validate as validate_artifact

MAIN = ("vps-contabo", "vps")
AUX = "vps-1"
HOSTS = (*MAIN, AUX)
ROOT = Path("/var/lib/xingzhi-release/trio")
APP = Path("/opt/xingzhi/rollout-trio")
ROUTERS = {host: Path("/var/lib/generation-router/control.sock") for host in HOSTS}
ROUTERS[MAIN[0]] = Path("/var/lib/xingzhi-rapid-router/control.sock")
BRIDGES = dict(zip(HOSTS, ("172.31.44.32/27", "172.22.0.0/16", "172.30.43.0/24"), strict=True))
MESH = {"vps": "10.79.44.1", "vps-contabo": "10.79.44.2", AUX: "10.79.44.3"}


def validate(item):
    require(set(item) - {"routes_sha256", "billing_sha256", "catalog_sha256", "config_parent"} == {"sha", "version", "assets", "digest", "mandatory", "compatible", "jobs",
                          "ports", "containers", "ips", "image", "schema"}, "unexpected manifest fields")
    if "config_parent" in item:
        require("catalog_sha256" in item and re.fullmatch("[0-9a-f]{64}", item["config_parent"]) and
                item["mandatory"] is True and item["jobs"]["worker"]==item["sha"], "invalid configuration generation")
    if "catalog_sha256" in item:
        require({"billing_sha256", "routes_sha256"} <= item.keys()
                and isinstance(item["catalog_sha256"], str)
                and re.fullmatch("[a-f0-9]{64}", item["catalog_sha256"]), "invalid configuration pin")
    if "billing_sha256" in item:
        require(isinstance(item["billing_sha256"], str) and re.fullmatch("[a-f0-9]{64}", item["billing_sha256"]),
                "invalid billing catalog digest")
    if "routes_sha256" in item:
        require(isinstance(item["routes_sha256"], str) and re.fullmatch("[a-f0-9]{64}", item["routes_sha256"]),
                "invalid route catalog digest")
    require(item.get("schema") == 3 and type(item.get("mandatory")) is bool, "invalid rollout schema")
    for field in ("ports", "containers", "ips"):
        require(type(item[field]) is dict and set(item[field]) == set(HOSTS), "missing node identity")
    ports = item["ports"]
    require(len(set(ports.values())) == 3, "ambiguous ports")
    validate_artifact(dict(item, ports=[ports[n] for n in MAIN]))
    require(re.fullmatch("sha256:[0-9a-f]{64}", item["image"]), "invalid image ID")
    for name in HOSTS:
        port = ports[name]
        require(type(port) is int and 20000 <= port < 30000, "invalid port")
        container = item["containers"][name]
        historical = name == MAIN[0] and port == 22494 and container == "xingzhi-rapid-web-22494"
        require(historical or container == f"xingzhi-release-{port}", "wrong web container")
        ip = ipaddress.ip_address(item["ips"][name])
        net = ipaddress.ip_network(BRIDGES[name])
        require(ip in net and net[1] < ip < net.broadcast_address, "wrong bridge")
        if name == MAIN[0]:
            require(ip >= net[16], "outside the production pool")
        if name == MAIN[1]:
            require(ip == net[2] or net[6] <= ip <= net[30], "reserved old host address")
        if name == AUX:
            require(ip >= net[20], "reserved gateway address")
    jobs = item["jobs"]
    require(type(jobs) is dict and set(jobs) == {"worker", "reader"}, "incomplete service pin")
    for pin in jobs.values():
        require(re.fullmatch("[a-f0-9]{40}", pin), "invalid service pin")


def target(release, name):
    return dict(release, port=release["ports"][name])


def key(item):
    validate(item)
    return hashlib.sha256(json.dumps(item, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def trusted(path, *, directory=False):
    s = path.lstat()
    check = stat.S_ISDIR if directory else stat.S_ISREG
    require(path.resolve() == path and check(s.st_mode) and s.st_uid == os.geteuid()
            and s.st_mode & 0o077 == 0 and (directory or s.st_nlink == 1), "untrusted release state")
    return path


def approved(identifier, root=ROOT):
    require(re.fullmatch("[0-9a-f]{64}", identifier), "invalid approval identifier")
    directory = trusted(root / "approved", directory=True)
    manifest = json.loads(trusted(directory / identifier).read_bytes())
    require(key(manifest) == identifier, "approval changed")
    return manifest
