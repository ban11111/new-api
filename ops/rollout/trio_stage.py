"""Node-local Web generations. Run as root under the gateway lock.

The application template comes from the active Web generation, never a Compose
master, data worker, usage reader or standby. No command modifies traffic.
"""
import argparse
import contextlib
import csv
from datetime import datetime
import fcntl
import hashlib
import http.client
import io
import ipaddress
import json
import os
from pathlib import Path
import re
import resource
import shutil
import socket
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
from urllib.parse import parse_qs, unquote, urlsplit

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

import trio_catalog as deployment
from controller import require
from traffic import LocalSocket, Unhealthy, Unsafe, control, status
from trio_manifest import AUX, HOSTS, MESH, ROOT, ROUTERS, approved, key, target, trusted, validate

SG, OLD, _ = HOSTS
CONFIG_CHECK = "commerce-inventory-v1"
REDIS_GUARD_SHA256 = "f2e324b9a3dd7b11f484f8646e2953266627314414d1d6a67d8628fa35bf9497"
NETWORK = "xingzhi_default"
DEPLOY = Path("/opt/xingzhi")
PROC = Path("/proc")
LEGACY = DEPLOY / "backups/releases"
STORE = LEGACY / "trio"
BRIDGE = {SG: "br-xingzhi", OLD: "br-f38d69faab47", AUX: "br-xingzhi"}
SUBNET = {SG: "172.31.44.32/27", OLD: "172.22.0.0/16", AUX: "172.30.43.0/24"}
DATA = {SG: Path("/var/lib/xingzhi-rapid-app/data"), OLD: DEPLOY / "node-data", AUX: DEPLOY / "data"}
MAIL = {SG: DATA[SG].parent / "email", OLD: DEPLOY / "email-auth", AUX: DEPLOY / "email-auth"}
MASK = Path("/var/lib/xz-aux-web-f61221f9/empty")
CADDY = {SG: Path("/usr/local/lib/xz-sg-edge/Caddyfile"),
         OLD: Path("/opt/starlace-edge/Caddyfile"), AUX: DEPLOY / "Caddyfile"}
RUNTIME = {SG: "/opt/xz-pg-live/runtime", OLD: "/opt/starlace-standby/runtime", AUX: ""}
GENERATION = "xingzhi.trio.generation"
# These immutable archives predate billing backups on Contabo. Pin their
# missing members to the restored copies verified against both other hosts.
LEGACY_SG_ARCHIVES = {
    "42f9bef755684f99a34191c264b2d0d4f6b22f2b1bc680cd3d1e699ece8f4ffa",
    "72b16f44391c83372e428dbacd21fc5293953b8b7c9a09279847d98a26d6a0d5",
}
RESTORED_BILLING = {
    "purchase.json": "88cea4b7a5c0298438cd050189e9470cafd010b650cc345ae7d5da4ffd9f44f5",
    "extra-input.json": "942ad8711c0e51439f1d6db9f8274c1bc38da58feab4c8d2d5c9c2b223a6ffe7",
    "procurement.json": "b7f74cc5de727ebe194f346c522b1d3e2ac31bada3fbfa85b6e8037e52e1e837",
}
WEB = set("""
PATH SESSION_SECRET CRYPTO_SECRET SESSION_COOKIE_SECURE SESSION_COOKIE_TRUSTED_URL
SQL_DSN FDE_REPORT_DSN REDIS_CONN_STRING SQL_MAX_OPEN_CONNS SQL_MAX_IDLE_CONNS REDIS_POOL_SIZE
EMAIL_AUTH_DIR EMAIL_AUTH_FROM EMAIL_AUTH_BREVO_FROM SYNC_FREQUENCY TEXT_BILLING_SHADOW_DIR
TEXT_BILLING_INDEPENDENT_CHAT_MODELS TEXT_BILLING_NATIVE_MODELS TEXT_BILLING_INDEPENDENT_MODELS
TEXT_ROUTE_CATALOG TEXT_ALERT_ENABLED IMAGE_R2_ACCOUNT IMAGE_R2_ACCESS_KEY IMAGE_R2_SECRET_KEY
STARLACE_COMMERCE STARLACE_COMMERCE_FLAG ORDINARY_REFERRALS_ENABLED FDE_STRIPE_LIVE
FDE_STRIPE_SECRET_KEY FDE_STRIPE_WEBHOOK_SECRET FDE_MAX_TOPUP_CNY YUNQU_PRICING_TOKEN
YUNQU_PRICING_CHANNEL_ID YUNQU_PRICING_GROUP TRUSTED_PROXIES NODE_NAME NODE_TYPE
GENERATION_CONTROL_DIR BATCH_UPDATE_ENABLED
""".split())


def run(*args, data=b"", timeout=30, env=None):
    # Credentials are confined to process environment or stdin. Never forward
    # command output or the input on failure.
    try:
        p = subprocess.run(args, input=data, capture_output=True, timeout=timeout, env=env)
    except subprocess.TimeoutExpired:
        raise Unsafe("local operation timeout") from None
    require(p.returncode == 0, "local operation failed")
    return p.stdout.decode().strip()


def docker(*args, **kwargs):
    return run("docker", *args, **kwargs)


def inspect(ref):
    return json.loads(docker("inspect", "--type=container", ref))[0]


def checksum(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def encode(obj):
    return json.dumps(obj, sort_keys=True, separators=(",", ":")).encode()


def manifest(name, item):
    release = dict(item)
    port = release.pop("port")
    validate(release)
    require(port == release["ports"][name], "generation belongs to another host")
    require(item["ips"][name] in pool(name), "address outside gateway pool")
    return release


def pool(name):
    network = ipaddress.ip_network(SUBNET[name])
    indices = {SG: range(16, 31), OLD: (2, *range(6, 31)), AUX: range(20, 255)}
    return tuple(str(network[i]) for i in indices[name])


def bridge(name):
    net, = json.loads(docker("network", "inspect", NETWORK))
    ipam, = net["IPAM"]["Config"]
    opts = net["Options"]
    require(net["Name"] == NETWORK and net["Driver"] == "bridge" and not net["EnableIPv6"]
            and not net["Internal"] and ipam["Subnet"] == SUBNET[name]
            and ipam["Gateway"] == str(ipaddress.ip_network(SUBNET[name])[1])
            and opts.get("com.docker.network.bridge.name", "br-" + net["Id"][:12]) == BRIDGE[name],
            "gateway bridge changed")
    if name == SG:
        require(ipam["IPRange"] == "172.31.44.48/28"
                and opts.get("com.docker.network.bridge.enable_icc") == "false", "SG isolation changed")
    require(Path("/etc/xz-data-app/switched").is_file()
            and run("systemctl", "is-active", "xz-data-pg.socket", "xz-data-redis.socket",
                    "xz-live-redis-guard.timer").splitlines() == ["active"] * 3,
            "local data relays unavailable")
    return net


def env_of(info):
    pairs = info["Config"]["Env"]
    env = dict(p.split("=", 1) for p in pairs)
    require(len(env) == len(pairs), "duplicate environment setting")
    if deployment.PIN in env:
        require(not env.keys() & (deployment.SECRETS | deployment.SETTINGS), "conflicting configuration")
        role = "worker" if env["NODE_TYPE"] == "worker" else "web"
        if env.get("SIXONER_USAGE_WORKER") == "true":
            require(not env.keys() & deployment.READER_SETTINGS, "reader overrides")
            role = "reader"
        env.update(deployment.environment(env[deployment.PIN], role))
    return env


def container_env(env):
    if deployment.PIN not in env:
        return env
    return {
        k: v
        for k, v in env.items()
        if k not in deployment.SECRETS | deployment.SETTINGS | deployment.READER_SETTINGS
    }


def endpoints(name, env):
    host = "172.31.44.33" if name == SG else "10.79.43.1"
    for setting, user, db, tls in (("SQL_DSN", "new_api", "/new_api", "disable"),
                                   ("FDE_REPORT_DSN", "fde_dashboard", "/fde", "require"),
                                   ("REDIS_CONN_STRING", None, "/0", None)):
        u = urlsplit(env[setting])
        require(u.hostname == host and u.password and (u.username or None) == user and u.path == db
                and not u.fragment and not any(c in unquote(u.password) for c in "\0\r\n"),
                "unsafe application endpoint")
        if user:
            params = parse_qs(u.query, keep_blank_values=True, strict_parsing=True)
            require(u.scheme in ("postgres", "postgresql") and u.port == 5432
                    and set(params) <= {"sslmode", "connect_timeout"} and params["sslmode"] == [tls],
                    "unexpected SQL transport")
        else:
            require(u.scheme == "redis" and u.port == 6379 and not u.query, "unexpected Redis transport")
        yield u, user, tls


def database_writer(name):
    if not os.path.lexists("/etc/xz-ha/route.json"):
        return OLD
    route = json.loads(trusted(Path("/etc/xz-ha/route.json")).read_bytes())
    require(route["node"] == name and route["scope"] == "xz"
            and route["backends"] == {n: MESH[n] + ":15432" for n in (OLD, SG)},
            "unverified writer proxy")
    with socket.socket(socket.AF_UNIX) as client:
        client.settimeout(2)
        client.connect("/run/xz-writer/admin.sock")
        client.sendall(b"show stat\n")
        client.shutdown(socket.SHUT_WR)
        with client.makefile() as stream:
            servers = [(row["svname"], row["status"]) for row in csv.DictReader(stream)
                       if row["# pxname"] == "writer"
                       and row["svname"] not in ("FRONTEND", "BACKEND")]
    require(len(servers) == 2 and set(dict(servers)) == {OLD, SG}
            and sorted(status for _, status in servers) == ["MAINT", "UP"], "ambiguous database writer")
    return next(host for host, status in servers if status == "UP")


def check_services(name, pid, env):
    writer = database_writer(name)
    client_ip, server_ip = ("127.0.0.1", "127.0.0.1") if name == writer else (MESH[name], MESH[writer])
    root = RUNTIME[name]
    ns = ("nsenter", "-t", str(pid), "-n", "--")
    for url, user, tls in endpoints(name, env):
        require("dev eth0" in run(*ns, "ip", "-4", "route", "get", url.hostname), "wrong data route")
        params = {"HOME": "/nonexistent", "PATH": "/usr/bin:/bin"}
        if root and (user or name == OLD):
            params["LD_LIBRARY_PATH"] = root + "/usr/lib/x86_64-linux-gnu"
        if user:
            params.update(PGUSER=user, PGHOST=url.hostname, PGPORT=str(url.port), PGDATABASE=url.path[1:],
                          PGSSLMODE=tls, PGPASSWORD=unquote(url.password), PGCONNECT_TIMEOUT="3",
                          PGOPTIONS="-c default_transaction_read_only=on -c statement_timeout=3000")
            command = (root + "/usr/lib/postgresql/16/bin/psql", "-XAtqw", "-v", "ON_ERROR_STOP=1",
                       "-c", "SELECT inet_client_addr(), inet_server_addr(), NOT pg_is_in_recovery(), "
                       "current_user=session_user, current_setting('server_version_num')::int/10000")
            expected = f"{client_ip}|{server_ip}|t|t|16"
        else:
            params["REDISCLI_AUTH"] = unquote(url.password)
            cli = "/usr/local/lib/starlace-r2/redis-cli" if name == SG else root + "/usr/bin/redis-cli"
            command = (cli, "--raw", "-h", url.hostname, "-p", str(url.port), "PING")
            expected = "PONG"
        require(run(*ns, *command, env=params, timeout=7) == expected, "private data preflight failed")
    require(database_writer(name) == writer, "writer changed during probe")


def image_check(item):
    image, = json.loads(docker("image", "inspect", "xingzhi:" + item["version"]))
    labels = image["Config"]["Labels"]
    layers = image["RootFS"]["Layers"]
    require(image["Id"] == item["image"] and image["Architecture"] == "amd64" and image["Os"] == "linux"
            and len(layers) == 5 and layers[0] ==
            "sha256:6143ee9e3de07e6ca35edaf392cf93dea566a5bcd0d3696607ae6c324193d099"
            and labels["org.opencontainers.image.revision"] == item["sha"]
            and labels["org.opencontainers.image.version"] == item["version"], "unapproved application image")


def route_catalog(name, env):
    catalog = Path(env["TEXT_ROUTE_CATALOG"])
    require(catalog.parent.parent == Path("/data") and re.fullmatch("ledger-[a-z0-9-]+", catalog.parent.name)
            and Path(env["TEXT_BILLING_SHADOW_DIR"]) == catalog.parent, "unexpected ledger location")
    path = DATA[name] / catalog.parent.name / catalog.name
    if catalog.name != "routes.json":
        match = re.fullmatch(r"routes-([a-f0-9]{64})\.json", catalog.name)
        require(match and 0 < trusted(path).stat().st_size < 32 * 1024 * 1024
                and checksum(path) == match[1], "unverified route catalog")
    return path


PRICE_FILES = ("purchase.json", "procurement.json")


def price_mounts(env, digest):
    if digest is None:
        return {}
    require(re.fullmatch("[a-f0-9]{64}", digest), "invalid price pin")
    base = trusted(ROOT / "billing" / digest, directory=True)
    paths = {str(Path(env["TEXT_BILLING_SHADOW_DIR"]) / f): trusted(base / f) for f in PRICE_FILES}
    require(all(0 < p.stat().st_size < 32 * 1024 * 1024 for p in paths.values())
            and hashlib.sha256(encode({p.name: checksum(p) for p in paths.values()})).hexdigest() == digest,
            "price catalog changed")
    return paths


def mounted_config(name, state, path, *, startup=False):
    # Docker can retain an old directory bind after a host-side replacement.
    # Check the actual inode, including for files which are read only at boot.
    try:
        host = DATA[name] if path.startswith("/data/") else MAIL[name]
        file = trusted(host / Path(path).name)
        meta = file.stat()
        require(stat.S_IMODE(meta.st_mode) == 0o600, "expected mode 0600")
        require(0 < meta.st_size <= 1024 * 1024, "invalid configuration size")
        if state["Running"]:
            mounted = PROC / str(state["Pid"]) / "root" / path.lstrip("/")
            require(not mounted.is_symlink() and mounted.samefile(file), "stale bind mount")
            if startup:
                started = datetime.fromisoformat(state["StartedAt"].replace("Z", "+00:00"))
                # Alert files may lose a temporary hard link just after launch.
                # The inventory marker also needs to have existed at startup.
                changed = meta.st_mtime
                if file.name == "inventory-enabled":
                    changed = max(changed, meta.st_ctime)
                require(changed <= started.timestamp(), "startup configuration changed")
        data = file.read_bytes()
        after = file.stat()
        require(os.path.samestat(after, meta) and after.st_ctime_ns == meta.st_ctime_ns
                and len(data) == meta.st_size, "configuration changed")
        return data
    except (OSError, ValueError, Unsafe) as error:
        reason = str(error) if isinstance(error, Unsafe) else "missing or unreadable"
        raise Unsafe(f"{name} {path}: {reason}") from None


def check_switches(name, env, state):
    require(env.get("STARLACE_COMMERCE") == "true"
            and env.get("STARLACE_COMMERCE_FLAG") == "/data/commerce.enabled"
            and env.get("EMAIL_AUTH_DIR") == "/run/starlace-email"
            and "INVENTORY_ENABLED" not in env, "invalid commerce or inventory settings")
    require(mounted_config(name, state, "/data/commerce.enabled").strip() == b"true",
            "commerce.enabled must be true")
    require(mounted_config(name, state, "/run/starlace-email/inventory-enabled",
                           startup=True).strip() == b"true", "inventory-enabled must be true")


ALERT_MASK = ROOT / "empty-alert"
ALERT_FILES = ("inventory-alert.json", "text-alert.json")


def runtime_revision(state, directory):
    path = PROC / str(state["Pid"]) / "root/run" / directory / "runtime-revision"
    require(path.is_file() and not path.is_symlink() and path.stat().st_size <= 19,
            "runtime configuration not loaded")
    revision = path.read_text()
    require(re.fullmatch("[1-9][0-9]*", revision), "invalid runtime revision")
    return int(revision)


def profile(name, info, port):
    cfg, host = info["Config"], info["HostConfig"]
    env = env_of(info)
    expected = WEB.copy()
    pin = env.get(deployment.PIN)
    require(bool(pin) == (cfg.get("Labels", {}).get("xingzhi.catalog") == "postgres-v1"), "missing catalog")
    if pin:
        expected.add(deployment.PIN)
        require(approved(cfg["Labels"][GENERATION])["catalog_sha256"] == pin, "wrong catalog")
    if name != SG:
        expected.add("FDE_STRIPE_RECONCILE_LIVE")
    if name == AUX:
        expected.add("TEXT_ALERT_FILE")
    require(set(env) == expected and env["NODE_TYPE"] == "slave"
            and env["NODE_NAME"] == info["Name"][1:] and env["BATCH_UPDATE_ENABLED"] == "false"
            and env["SESSION_COOKIE_SECURE"] == "true" and env["EMAIL_AUTH_DIR"] == "/run/starlace-email"
            and env["GENERATION_CONTROL_DIR"] == "/run/generation"
            and all(env[k] for k in ("SESSION_SECRET", "CRYPTO_SECRET", "EMAIL_AUTH_FROM",
                                    "FDE_STRIPE_SECRET_KEY", "FDE_STRIPE_WEBHOOK_SECRET"))
            and env["TRUSTED_PROXIES"].strip().lower() not in ("", "none"), "invalid Web-only profile")
    require(0 <= int(env["SQL_MAX_IDLE_CONNS"]) <= int(env["SQL_MAX_OPEN_CONNS"])
            and min(int(env["SQL_MAX_OPEN_CONNS"]), int(env["REDIS_POOL_SIZE"])) > 0, "invalid pool sizes")
    managed = cfg.get("Labels", {}).get("xingzhi.runtime") == "postgres-v1"
    if not managed:
        check_switches(name, env, info["State"])
    elif info["State"]["Running"] and info["State"].get("Health", {}).get("Status") == "healthy":
        runtime_revision(info["State"], "generation")
    list(endpoints(name, env))
    require(cfg["Entrypoint"] == ["/new-api"] and not cfg.get("Cmd")
            and not host["Privileged"] and not host["PublishAllPorts"]
            and host["NetworkMode"] == NETWORK and set(info["NetworkSettings"]["Networks"]) == {NETWORK}
            and host["PortBindings"] == {"3000/tcp": [{"HostIp": "127.0.0.1", "HostPort": str(port)}]}
            and set(host["Tmpfs"]) == {"/run/generation"}, "unsafe Web container")
    catalog = Path(env["TEXT_ROUTE_CATALOG"])
    route_catalog(name, env)
    mail = deployment.verify_mount(info, pin, "web") if pin else MAIL[name]
    mounts = {(str(DATA[name]), "/data", True), (str(mail), deployment.MOUNT, False)}
    if managed and not pin:
        for filename in ALERT_FILES:
            if (MAIL[name] / filename).exists():
                require(trusted(ALERT_MASK).stat().st_size == 0, "missing alert mask")
                dst = "/run/starlace-email/" + filename
                mounts.add((str(ALERT_MASK), dst, False))
                if info["State"]["Running"]:
                    path = PROC / str(info["State"]["Pid"]) / "root" / dst.lstrip("/")
                    require(path.samefile(ALERT_MASK), "alert credential visible in Web")
    if name == AUX:
        require(trusted(MASK).stat().st_size == 0, "missing empty read-key mask")
        mounts.add((str(MASK), str(catalog.with_name("sixoner-read.key")), False))
    if any(Path(m["Destination"]).name in PRICE_FILES for m in info["Mounts"]):
        release = approved(cfg["Labels"][GENERATION])
        mounts.update((str(path), dst, False) for dst, path in price_mounts(env, release["billing_sha256"]).items())
    require(all(m["Type"] == "bind" for m in info["Mounts"])
            and {(m["Source"], m["Destination"], m["RW"]) for m in info["Mounts"]} == mounts,
            "unexpected Web mount")
    return env


def identity(name, item):
    release = manifest(name, item)
    container = item["containers"][name]
    d = inspect(container)
    env = profile(name, d, item["port"])
    expected = f"routes-{item['routes_sha256']}.json" if "routes_sha256" in item else "routes.json"
    require(Path(env["TEXT_ROUTE_CATALOG"]).name == expected, "unapproved route catalog")
    pins = price_mounts(env, release.get("billing_sha256"))
    observed = {m["Destination"]: Path(m["Source"]) for m in d["Mounts"]
                if Path(m["Destination"]).name in PRICE_FILES}
    require(observed == pins, "wrong price mounts")
    labels = d["Config"]["Labels"]
    require(d["Name"] == "/" + container and d["Image"] == item["image"]
            and labels["org.opencontainers.image.revision"] == item["sha"]
            and labels["org.opencontainers.image.version"] == item["version"], "generation mismatch")
    network = d["NetworkSettings"]["Networks"][NETWORK]
    ip = item["ips"][name]
    if GENERATION in labels:
        require(labels[GENERATION] == key(release) and d["HostConfig"]["CapDrop"] == ["ALL"]
                and "no-new-privileges:true" in d["HostConfig"]["SecurityOpt"]
                and network["IPAMConfig"]["IPv4Address"] == ip, "unapproved candidate identity")
    else:
        require(item["port"] == {SG: 22494, OLD: 22294, AUX: 22594}[name], "unknown historical generation")
    if d["State"]["Running"]:
        require(network["IPAddress"] == ip, "running address drift")
    return d


def reader_check(name, item):
    if name != OLD:
        return
    ids = docker("ps", "-q", "--filter", "network=" + NETWORK).split()
    readers = [d for d in json.loads(docker("inspect", *ids)) if any(
        k.startswith("SIXONER_") for k in env_of(d))]
    require(len(readers) == 1, "unexpected usage reader count")
    reader = readers[0]
    env = env_of(reader)
    require(reader["Name"].startswith("/xingzhi-sixoner-") and not reader["HostConfig"]["PortBindings"]
            and reader["State"]["Health"]["Status"] == "healthy" and env["HOST"] == "127.0.0.1"
            and env["SIXONER_USAGE_MODE"] == "apply" and env["SIXONER_USAGE_WORKER"] == "true",
            "independent usage reader changed")
    if "jobs" in item:
        # Warming a candidate or rollback Web does not transfer the jobs.
        from controller import Journal

        state = Journal(ROOT).read()
        allowed = [state["live"]]
        running = state.get("running")
        if running and len(running["receipts"]) == len(running["order"]):
            allowed.append(running["dest"])
        require(
            any(
                reader["Config"]["Labels"]["org.opencontainers.image.revision"] == m["jobs"]["reader"]
                and (
                    env.get(deployment.PIN) == m.get("catalog_sha256")
                    if m["jobs"]["reader"] == m["jobs"]["worker"]
                    else deployment.PIN not in env
                )
                for m in allowed
            ),
            "usage reader revision mismatch",
        )


def check(name, item):
    bridge(name)
    image_check(item)
    info = identity(name, item)
    billing_files(name, env_of(info), item.get("billing_sha256"))
    state = info["State"]
    require(state["Running"] and state["Health"]["Status"] == "healthy", "Web service unhealthy")
    root = Path("/proc", str(state["Pid"]), "root")
    require(checksum(root / "new-api") == item["digest"]
            and (root / "run/generation/admission.sock").is_socket(), "Web binary or admission mismatch")
    for dst, path in price_mounts(env_of(info), item.get("billing_sha256")).items():
        require((root / dst.lstrip("/")).samefile(path), "stale price mount")
    if name == AUX:
        masked = root / env_of(info)["TEXT_BILLING_SHADOW_DIR"].lstrip("/") / "sixoner-read.key"
        require(masked.samefile(MASK), "reader credential visible in auxiliary Web")
    reader_check(name, item)
    require(status(item["port"]) == item["version"], "wrong application version")
    for path, expected in item["assets"].items():
        fetch(item["port"], path, expected)
    final = inspect(info["Name"][1:])
    require(final["Id"] == info["Id"] and final["State"]["Pid"] == state["Pid"], "Web replaced")
    return True


def fetch(port, path, expected, output=None):
    require(re.fullmatch(r"/static/[A-Za-z0-9_./-]+", path) and not any(
        x in ("", ".", "..") for x in path[1:].split("/")), "unsafe asset")
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
    try:
        conn.request("GET", path, headers={"Host": "starlace-ai.com", "Accept-Encoding": "identity",
                                          "Connection": "close"})
        resp = conn.getresponse()
        require(resp.status == 200, "asset unavailable")
        digest = hashlib.sha256()
        while block := resp.read(131072):
            digest.update(block)
            if output is not None:
                output.write(block)
        require(digest.hexdigest() == expected, "asset checksum mismatch")
    finally:
        conn.close()


def file_identity(path):
    s = trusted(path).stat()
    return [s.st_dev, s.st_ino, s.st_size, s.st_ctime_ns, s.st_mtime_ns]


def verify_oci(stream, item):
    with tarfile.open(fileobj=stream, mode="r:") as image:
        descriptor, = json.load(image.extractfile("index.json"))["manifests"]
        require(descriptor["digest"] == item["image"], "backup image identity")
        blob = image.extractfile("blobs/sha256/" + item["image"][7:])
        require(hashlib.file_digest(blob, "sha256").hexdigest() == item["image"][7:], "OCI index mismatch")
        manifest_row, = json.load(image.extractfile("manifest.json"))
        require("xingzhi:" + item["version"] in manifest_row["RepoTags"]
                and len(manifest_row["Layers"]) == 5, "wrong backup tag or layers")


def image_reference(item, initialize):
    # The protected legacy archive may already be the sole copy of this image.
    # A new image is saved at most once, even for same-commit rehearsals.
    image_id = item["image"][7:]
    prefix = "image-" + image_id + "-"
    archives = list(LEGACY.glob(item["sha"] + "-*.tar"))
    copies = list(STORE.glob(prefix + "*.tar"))
    require(len(archives) + len(copies) <= 1, "ambiguous image archive")
    if not archives and not copies:
        require(initialize, "missing image backup")
        with tempfile.TemporaryDirectory(dir=STORE) as tmp:
            image = Path(tmp) / "image.tar"
            docker("image", "save", "-o", str(image), "xingzhi:" + item["version"], timeout=360)
            image.chmod(0o600)
            with image.open("rb") as f:
                verify_oci(f, item)
                os.fsync(f.fileno())
            final = STORE / (prefix + checksum(image) + ".tar")
            os.link(image, final)
        copies = [final]
    path, = archives or copies
    signature = file_identity(path)
    if initialize:
        require(path.stem.rsplit("-", 1)[1] == checksum(path), "backing archive checksum")
        if archives:
            with tarfile.open(path, "r:") as legacy:
                old = json.load(legacy.extractfile("release.json"))
                require(all(old[k] == item[k] for k in ("sha", "version", "digest", "assets")),
                        "legacy archive changed")
                verify_oci(legacy.extractfile("image.tar"), item)
        else:
            with path.open("rb") as f:
                verify_oci(f, item)
        require(file_identity(path) == signature, "archive replaced during verification")
    return {"path": str(path), "identity": signature}


def billing_files(name, env, digest=None):
    directory = trusted(DATA[name] / Path(env["TEXT_ROUTE_CATALOG"]).parent.name, directory=True)
    pinned = {p.name: p for p in price_mounts(env, digest).values()}
    result = {}
    for filename in RESTORED_BILLING:
        if filename == "extra-input.json" and deployment.PIN in env:
            pin = env[deployment.PIN]
            body = trusted(deployment.directory(pin, "web") / "catalog.json").read_bytes()
            require(deployment.digest(body) == pin, "unexpected billing configuration")
            result[filename] = json.loads(body)["files"][filename].encode()
            continue
        path = pinned.get(filename, directory / filename)
        require(path.is_file(), f"missing billing file: {filename}")
        s = path.lstat()
        require(stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and not s.st_mode & 0o022
                and 0 < s.st_size < 32 * 1024 * 1024, f"unsafe billing file: {filename}")
        body = path.read_bytes()
        if s.st_uid != os.geteuid():
            # This one pre-existing catalog is owned by its original uploader.
            # Accept only an exact copy with the same owner and permissions.
            require(path.name == "extra-input.json" and name != SG, "untrusted catalog owner")
            for old in LEGACY.glob("*.tar"):
                with tarfile.open(trusted(old), "r:") as tar:
                    if path.name not in tar.getnames():
                        continue
                    entry = tar.getmember(path.name)
                    if (entry.isfile() and (entry.uid, entry.gid, entry.mode, entry.size)
                            == (s.st_uid, s.st_gid, stat.S_IMODE(s.st_mode), len(body))
                            and tar.extractfile(entry).read() == body):
                        break
            else:
                raise Unsafe("unverified legacy catalog")
        try:
            data = json.loads(body.decode("utf-8"))
        except ValueError:
            raise Unsafe(f"invalid billing JSON: {filename}") from None
        kind = str if filename == "purchase.json" else dict
        require(isinstance(data, dict) and data and all(
            k.strip() and isinstance(v, kind) and v for k, v in data.items()
        ), f"invalid billing map: {filename}")
        result[filename] = body
    return result


def archive_members(name, item, container, reference):
    env = env_of(container)
    config = container["Config"]
    host = container["HostConfig"]
    # No Docker dumps, authentication directory copies or unrelated job secrets.
    web = {k: config[k] for k in ("Env", "Entrypoint", "Cmd", "Healthcheck", "Labels")}
    web["HostConfig"] = {k: host[k] for k in ("Tmpfs", "PortBindings", "NetworkMode", "SecurityOpt",
                                              "CapDrop", "LogConfig")}
    web["mounts"] = sorted([m["Source"], m["Destination"], m["RW"]] for m in container["Mounts"])
    web["id"] = container["Id"]
    members = {"release.json": encode(item), "image.json": encode(reference), "web.json": encode(web)}
    config_paths = [CADDY[name], Path("/etc/xz-data-app/links.py"),
                    Path("/etc/xz-data-app/pg.env"), Path("/etc/xz-data-app/redis.env"),
                    Path("/etc/systemd/system/xingzhi-rapid-router.service") if name == SG
                    else Path("/etc/starlace/generation-router.env"), route_catalog(name, env)]
    members.update(billing_files(name, env, item.get("billing_sha256")))
    for path in config_paths:
        s = path.lstat()
        require(path.resolve() == path and stat.S_ISREG(s.st_mode) and s.st_nlink == 1
                and not s.st_mode & 0o022 and 0 < s.st_size < 32 * 1024 * 1024, "invalid gateway input")
        body = path.read_bytes()
        require(s.st_uid == 0, "untrusted gateway input owner")
        members[path.name] = body
    return members


def verify_pg_target(name, archived, current):
    # Once HA is commissioned, a historical backup cannot pin either relay to a previous primary.
    fixed = b"TARGET=127.0.0.1:15432\n" if name == OLD else b"TARGET=10.79.44.1:15432\n"
    local = b"TARGET=127.0.0.1:25435\n"
    marker = Path("/etc/xz-ha/route.json")
    if not os.path.lexists(marker):
        require(current == archived == fixed, "unverified fixed database target")
        return
    route = json.loads(trusted(marker).read_bytes())
    require(route["node"] == name and route["scope"] == "xz" and
            route["backends"] == {node: MESH[node] + ":15432" for node in (OLD, SG)}
            and archived in (local, fixed) and current == local, "unsafe database target")
    run("systemctl", "is-active", "--quiet", "xz-writer.service")
    for unit in (["xz-data-pg"] if name == AUX else ["xz-data-pg", "xz-data-fde"]):
        pid = int(run("systemctl", "show", unit + ".service", "-p", "MainPID", "--value"))
        require(pid > 1, "inactive database relay")
        proc = Path("/proc", str(pid))
        require(os.readlink(proc / "exe") == "/usr/lib/systemd/systemd-socket-proxyd"
                and (proc / "cmdline").read_bytes().split(b"\0")[-2:] == [b"127.0.0.1:25435", b""]
                and (proc / "cgroup").read_text().strip() == f"0::/system.slice/{unit}.service",
                "stale database relay")


def verify_redis_target(name, archived, current):
    # Sentinel may promote either primary. Never restore a historic target
    # blindly or accept other environment directives as part of a failover.
    allowed = {f"TARGET={MESH[h]}:26380\n".encode() for h in (SG, OLD)}
    require(archived in allowed and current in allowed, "invalid Redis target")
    address = current.decode().strip().removeprefix("TARGET=")
    guard = trusted(Path("/etc/xz-data-app/redis_guard.py")).read_bytes()
    require(hashlib.sha256(guard).hexdigest() == REDIS_GUARD_SHA256, "unverified Redis guard")
    # Run the exact checked bytes in isolation. status validates the Sentinel
    # majority, primary run ID, online replica, persistence and fresh lease.
    check = b"\nLOCAL = IPS[HOSTS.index(sys.argv[1])]\nstatus()\n"
    report = run("/usr/bin/python3", "-IB", "-", name,
                 data=b"__name__ = 'guard_check'\n" + guard + check, timeout=6)
    leader, _, epoch = report.rpartition(" ")
    require(leader.endswith(" " + address) and epoch.isdigit(), "Redis leader mismatch")
    term = trusted(Path("/var/lib/xz-live-redis-v1/route-term")).read_text().split()
    require(term == [epoch, address.split(":")[0]], "Redis routing epoch mismatch")
    run("systemctl", "is-active", "--quiet", "xz-live-redis-guard-expiry.timer")
    pid = run("systemctl", "show", "-p", "MainPID", "--value", "xz-data-redis.service")
    require(pid.isdigit() and int(pid) > 0, "Redis proxy unavailable")
    proc = PROC / pid
    require((proc / "exe").samefile("/usr/lib/systemd/systemd-socket-proxyd")
            and (proc / "cmdline").read_bytes().split(b"\0")[1:] ==
            [b"--connections-max=1024", address.encode(), b""]
            and trusted(Path("/etc/xz-data-app/redis.env")).read_bytes() == current,
            "Redis proxy changed")


def archive(name, item, *, initialize=False):
    release = manifest(name, item)
    identifier = key(release)
    if initialize:
        require(approved(identifier) == release, "unapproved archive")
        image_check(item)
        for folder in (LEGACY.parent, LEGACY, STORE):
            folder.mkdir(mode=0o700, exist_ok=True)
            trusted(folder, directory=True)
    trusted(STORE, directory=True)
    prefix = identifier + "-" + str(item["port"]) + "-"
    paths = list(STORE.glob(prefix + "*.tar"))
    require(len(paths) <= 1, "ambiguous generation archive")
    require(paths or initialize, "missing generation archive")
    d = identity(name, item)
    ref = image_reference(item, initialize and not paths)
    members = archive_members(name, item, d, ref)
    if not paths:
        with tempfile.TemporaryDirectory(dir=STORE) as tmp:
            temp = Path(tmp) / "generation.tar"
            with temp.open("xb") as f:
                os.fchmod(f.fileno(), 0o600)
                with tarfile.open(fileobj=f, mode="w") as tar:
                    for label, content in members.items():
                        entry = tarfile.TarInfo(label)
                        entry.mode, entry.size = 0o600, len(content)
                        tar.addfile(entry, io.BytesIO(content))
                f.flush()
                os.fsync(f.fileno())
            final = STORE / (prefix + checksum(temp) + ".tar")
            os.link(temp, final)
        paths = [final]
        sync_dir(STORE)
    path, = paths
    digest = checksum(trusted(path))
    require(path.name == prefix + digest + ".tar", "corrupt generation archive")
    if name == SG and digest in LEGACY_SG_ARCHIVES:
        for filename, expected in RESTORED_BILLING.items():
            require(hashlib.sha256(members.pop(filename)).hexdigest() == expected,
                    "restored billing file changed")
    with tarfile.open(path, "r:") as tar:
        require(sorted(tar.getnames()) == sorted(members), "incomplete archive")
        for label, content in members.items():
            entry = tar.getmember(label)
            require(entry.isfile() and (entry.size == len(content) or (label == "pg.env" and entry.size <= 32)), "deployment changed since archive")
            saved = tar.extractfile(entry).read()
            if label == "pg.env":
                verify_pg_target(name, saved, content)
            elif label == "redis.env":
                verify_redis_target(name, saved, content)
            else:
                require(saved == content, "deployment changed since archive")
    return digest


def sync_dir(path):
    fd = os.open(path, os.O_DIRECTORY | os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


@contextlib.contextmanager
def reservations(name):
    root = trusted(ROOT, directory=True)
    lock = (ROOT.parent if name == AUX else root) / "gateway-address.lock"
    fd = os.open(lock, os.O_APPEND | os.O_CREAT | os.O_WRONLY | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "ab"):
        fcntl.flock(fd, fcntl.LOCK_EX)
        path = root / "addresses.json"
        existing = json.loads(trusted(path).read_bytes()) if path.exists() else {}
        now = time.time()
        leases = {ip: v for ip, v in existing.items() if v["until"] > now}
        yield leases
        with tempfile.NamedTemporaryFile(dir=root, delete=False) as f:
            f.write(encode(leases))
            f.flush()
            os.fsync(f.fileno())
        os.replace(f.name, path)
        sync_dir(root)


def occupied(name, *, staging=None):
    net = bridge(name)
    used = {v["IPv4Address"].split("/")[0] for v in net["Containers"].values()}
    ids = docker("ps", "-aq", "--no-trunc").split()
    require(ids, "empty host inventory")
    fmt = "{{json .NetworkSettings.Networks.xingzhi_default}}"
    rows = docker("inspect", "-f", fmt, *ids).splitlines()
    require(len(rows) == len(ids), "incomplete network inventory")
    for line in rows:
        endpoint = json.loads(line)
        if endpoint:
            used.add(endpoint.get("IPAddress"))
            used.add((endpoint.get("IPAMConfig") or {}).get("IPv4Address"))
    from trio_retention import reclaimed

    present = set(ids)
    for p in trusted(ROOT / "approved", directory=True).iterdir():
        if not re.fullmatch("[a-f0-9]{64}", p.name):
            continue
        record = approved(p.name)
        if reclaimed(name, record, present):
            require(p.name != staging, "cannot stage a reclaimed generation")
            continue
        if p.name != staging:
            used.add(record["ips"][name])
    if name == AUX:
        legacy = ROOT.parent
        path = legacy / "gateway-address.json"
        if path.exists():
            used.update(ip for ip, entry in json.loads(trusted(path).read_bytes()).items()
                        if entry["until"] > time.time())
        journal = json.loads(trusted(legacy / "journal.json").read_bytes())
        require(journal["frozen"] and not journal["running"] and not journal["pending"], "legacy queue active")
        used.update(v["primary_ip"] for v in [journal["live"], journal.get("previous"), *journal["retired"]]
                    if v and not v.get("baseline"))
    return used


def source(name):
    state = control(str(ROUTERS[name]))
    require(not state["withdrawn"], "active Web withdrawn")
    port = state["active"]
    container = ("xingzhi-rapid-web-22494" if name == SG and port == 22494
                 else "xingzhi-release-" + str(port))
    d = inspect(container)
    require(d["State"]["Running"] and d["State"]["Health"]["Status"] == "healthy"
            and d["NetworkSettings"]["Networks"][NETWORK]["IPAddress"] in pool(name),
            "missing healthy Web template")
    profile(name, d, port)
    return d


def probe(name, address, image, env):
    require(address in pool(name), "unapproved gateway address")
    cid = docker("run", "--detach", "--rm", "--pull=never", "--network", NETWORK, "--ip", address,
                 "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
                 "--entrypoint", "/bin/sleep", image, "60")
    require(re.fullmatch("[0-9a-f]{64}", cid), "temporary probe identity")
    try:
        d = inspect(cid)
        require(d["Image"] == image and d["State"]["Running"] and d["State"]["Pid"] > 1
                and d["NetworkSettings"]["Networks"][NETWORK]["IPAddress"] == address,
                "wrong gateway probe endpoint")
        check_services(name, d["State"]["Pid"], env)
    finally:
        docker("stop", "--time", "2", cid)


def ensure_slot(port):
    require(type(port) is int and 20000 <= port < 30000, "invalid port")
    require(not docker("ps", "-aq", "--filter", f"name=^/xingzhi-release-{port}$")
            and not run("ss", "-Hln", "sport", "=", ":" + str(port)), "generation slot in use")


def reserve(name, sha, port, *, staging=None):
    require(re.fullmatch("[a-f0-9]{40}", sha), "invalid revision")
    with reservations(name) as leases:
        ensure_slot(port)
        active = source(name)
        used = occupied(name, staging=staging)
        slot = None
        if name == AUX and (ROOT / "aux-slot").exists():
            slot = json.loads(trusted(ROOT / "aux-slot").read_bytes())
            if staging is None:
                used.add(slot["ip"])
                require(port != slot["port"], "reserved offline port")
        if staging is not None:
            require(name == AUX and slot and slot["port"] == port and approved(staging)["sha"] == sha
                    and slot["ip"] not in leases, "invalid deferred reservation")
        existing = [ip for ip, v in leases.items() if v["sha"] == sha and v["port"] == port]
        require(len(existing) <= 1 and not any(v["port"] == port and v["sha"] != sha
                                             for v in leases.values()), "address reservation conflict")
        if staging is not None:
            existing = [slot["ip"]]
        choices = existing or [ip for ip in pool(name) if ip not in leases and ip not in used]
        require(choices and choices[0] not in used, "no free gateway address")
        address = choices[0]
        probe(name, address, active["Image"], env_of(active))
        leases[address] = {"sha": sha, "port": port, "source": active["Id"], "until": int(time.time()) + 1800}
        return address


def recipe(name, item, active):
    release = manifest(name, item)
    env = env_of(active)
    pin = release.get("catalog_sha256")
    if pin:
        env[deployment.PIN] = pin
        env.update(deployment.environment(pin, "web"))
    env["NODE_NAME"] = item["containers"][name]
    if "routes_sha256" in release:
        env["TEXT_ROUTE_CATALOG"] = str(Path(env["TEXT_BILLING_SHADOW_DIR"]) / f"routes-{release['routes_sha256']}.json")
    else:
        require(Path(env["TEXT_ROUTE_CATALOG"]).name == "routes.json", "missing route catalog pin")
    route_catalog(name, env)
    # Six simultaneously warm Web generations must fit the shared SQL budget.
    limit = min(int(env["SQL_MAX_OPEN_CONNS"]), 4)
    env["SQL_MAX_OPEN_CONNS"] = str(limit)
    env["SQL_MAX_IDLE_CONNS"] = str(min(int(env["SQL_MAX_IDLE_CONNS"]), limit))
    pins = price_mounts(env, release.get("billing_sha256"))
    require(pins or not any(Path(m["Destination"]).name in PRICE_FILES for m in active["Mounts"]),
            "missing price pin")
    volumes = [{"type": "bind", "source": m["Source"], "target": m["Destination"],
                "read_only": not m["RW"], "bind": {"create_host_path": False}}
               for m in active["Mounts"] if m["Destination"] not in pins]
    volumes.extend({"type": "bind", "source": str(path), "target": dst, "read_only": True,
                    "bind": {"create_host_path": False}} for dst, path in pins.items())
    if pin:
        volumes = [v for v in volumes if not v["target"].startswith(deployment.MOUNT)]
        volumes.append({"type": "bind", "source": str(deployment.directory(pin, "web")),
                        "target": deployment.MOUNT, "read_only": True, "bind": {"create_host_path": False}})
    existing = {v["target"] for v in volumes}
    for filename in (() if pin else ALERT_FILES):
        dst = "/run/starlace-email/" + filename
        if (MAIL[name] / filename).exists() and dst not in existing:
            if not ALERT_MASK.exists():
                ALERT_MASK.touch(mode=0o600, exist_ok=False)
            require(trusted(ALERT_MASK).stat().st_size == 0, "invalid alert mask")
            volumes.append({"type": "bind", "source": str(ALERT_MASK), "target": dst,
                            "read_only": True, "bind": {"create_host_path": False}})
    web = dict(container_name=env["NODE_NAME"], environment=env, image="xingzhi:" + item["version"],
               pull_policy="never", restart="no", labels={GENERATION: key(release)}, volumes=volumes,
               networks={"default": {"ipv4_address": item["ips"][name]}},
               ports=[f"127.0.0.1:{item['port']}:3000"], tmpfs=["/run/generation:mode=0700,size=1m"],
               cap_drop=["ALL"], security_opt=["no-new-privileges:true"],
               healthcheck={"test": active["Config"]["Healthcheck"]["Test"], "interval": "30s",
                            "timeout": "5s", "start_period": "10s", "retries": 3},
               logging={"driver": "json-file", "options": {"max-size": "10m", "max-file": "3"}})
    return {"services": {"web": web}, "networks": {"default": {"external": True, "name": NETWORK}}}


def create(name, item):
    release = manifest(name, item)
    identifier = key(release)
    require(approved(identifier) == release, "unapproved Web generation")
    image_check(item)
    reader_check(name, item)
    ip = item["ips"][name]
    with reservations(name) as leases:
        lease = leases.get(ip, {})
        require(lease.get("sha") == item["sha"] and lease.get("port") == item["port"],
                "missing or expired address reservation")
        ensure_slot(item["port"])
        active = source(name)
        require(lease["source"] == active["Id"], "template changed")
        require(ip not in occupied(name, staging=identifier), "address no longer available")
        spec = recipe(name, item, active)
        settings = spec["services"]["web"]["environment"]
        billing_files(name, settings, item.get("billing_sha256"))
        probe(name, ip, item["image"], settings)
        require(approved(identifier) == release and source(name)["Id"] == active["Id"]
                and lease["until"] > time.time(), "generation changed during preflight")
        # Escape interpolation after resolving the template. Nothing runs
        # before the local artifact and mounted files have been archived.
        spec["services"]["web"]["environment"] = container_env(settings)
        docker("compose", "-p", item["containers"][name], "-f", "-", "create", "--no-recreate",
               "--pull", "never", "--no-build", "web", data=encode(spec).replace(b"$", b"$$"), timeout=90)
        created = identity(name, item)
        require(created["State"]["Status"] == "created" and env_of(created) == settings
                and created["HostConfig"]["RestartPolicy"]["Name"] == "no", "unexpected staged Web")
        del leases[ip]
    return archive(name, item, initialize=True)


def warm(name, item):
    info = identity(name, item)
    if info["State"]["Running"]:
        return True
    archive(name, item)
    state = info["State"]
    require(GENERATION in info["Config"]["Labels"] and state["Status"] in ("created", "exited")
            and not state["OOMKilled"] and not state["ExitCode"]
            and info["HostConfig"]["RestartPolicy"]["Name"] == "no", "cannot start generation")
    route = control(str(ROUTERS[name]))
    require(not route["withdrawn"] and route["active"] != item["port"], "route no longer stable")
    bridge(name)
    image_check(item)
    reader_check(name, item)
    docker("start", info["Id"])
    for _ in range(45):
        d = identity(name, item)
        require(d["Id"] == info["Id"] and d["State"]["Running"], "candidate exited")
        if d["State"]["Health"]["Status"] == "healthy":
            check_services(name, d["State"]["Pid"], env_of(d))
            check(name, item)
            require(control(str(ROUTERS[name]))["active"] == route["active"], "route changed during warmup")
            docker("update", "--restart=unless-stopped", info["Id"])
            require(inspect(info["Id"])["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped",
                    "failed to persist verified generation")
            return True
        time.sleep(1)
    raise Unhealthy("Web warmup timeout")


def publish(name, item):
    identity(name, item)
    root = trusted(Path(ROUTERS[name]).parent, directory=True)
    for path, expected in item["assets"].items():
        require(not any(x in ("", ".", "..") for x in path[1:].split("/")), "ambiguous asset path")
        folder = root
        for part in path[1:].split("/")[:-1]:
            folder = folder / part
            folder.mkdir(mode=0o700, exist_ok=True)
            require(folder.resolve() == folder and folder.stat().st_uid == os.geteuid()
                    and not folder.stat().st_mode & 0o022, "untrusted static directory")
        dest = folder / Path(path).name
        if not os.path.lexists(dest):
            with tempfile.NamedTemporaryFile(dir=root) as tmp:
                fetch(item["port"], path, expected, tmp)
                tmp.flush()
                os.fsync(tmp.fileno())
                os.link(tmp.name, dest)
                sync_dir(folder)
        require(dest.is_file() and not dest.is_symlink() and dest.stat().st_uid == os.geteuid()
                and not dest.stat().st_mode & 0o022 and checksum(dest) == expected, "static asset conflict")
    return True


def park(name, item):
    """Prove the historical generation is drained without losing a dynamic IP."""
    info = identity(name, item)
    require(GENERATION not in info["Config"]["Labels"]
            and info["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped", "not a hot baseline")
    port = item["port"]
    before = control(str(ROUTERS[name]))
    require(not before["withdrawn"] and before["active"] != port, "baseline still serving")
    if before["requests"].get(str(port)):
        return False
    check(name, item)
    after = control(str(ROUTERS[name]))
    latest = identity(name, item)
    require(not after["withdrawn"] and after["active"] == before["active"]
            and (latest["Id"], latest["State"]["Pid"]) == (info["Id"], info["State"]["Pid"]),
            "baseline changed during park")
    return not after["requests"].get(str(port))


def confirm_failed(name, item):
    """A health failure is actionable only on an unchanged Web with healthy data."""
    fingerprint = None
    for attempt in range(2):
        if attempt:
            time.sleep(2)
        bridge(name)
        image_check(item)
        digest = archive(name, item)
        info = identity(name, item)
        state = info["State"]
        require(state["Running"] and state["Pid"] > 1 and not state["Restarting"]
                and checksum(Path("/proc", str(state["Pid"]), "root/new-api")) == item["digest"],
                "ambiguous Web process")
        current = (info["Id"], state["Pid"], state["StartedAt"], digest)
        require(fingerprint is None or fingerprint == current, "generation changed during failure check")
        fingerprint = current
        check_services(name, state["Pid"], env_of(info))
        try:
            version = status(item["port"])
        except Unhealthy as error:
            # Authentication, redirects, client errors and timeouts cannot
            # establish an application failure. Throttled propagates unchanged.
            require(str(error) == "setup incomplete" or re.fullmatch(r"health HTTP 5[0-9]{2}", str(error)),
                    "ambiguous health response")
        else:
            require(version == item["version"], "unexpected responding version")
            return False
        final = identity(name, item)
        require((final["Id"], final["State"]["Pid"], final["State"]["StartedAt"]) == current[:3],
                "generation changed after failed probe")
    return True


def retire(name, item):
    info = identity(name, item)
    require(GENERATION in info["Config"]["Labels"], "preserve original Web generation")
    return stop_drained(name, item, info)


def retire_baseline(name, item, standby):
    """Keep all original containers; stop one only after a later release is serving.

    The replacement must be the exact same previously exercised artifact, with
    an independent address, approval and verified backup on this host.
    """
    for generation in (item, standby):
        record = manifest(name, generation)
        require(approved(key(record)) == record, "unapproved baseline generation")
    fields = ("sha", "version", "image", "digest", "assets", "jobs")
    require(all(item[k] == standby[k] for k in fields)
            and item["port"] != standby["port"] and item["ips"][name] != standby["ips"][name],
            "different or aliased cold backup")
    original, cold = identity(name, item), identity(name, standby)
    require(GENERATION not in original["Config"]["Labels"] and GENERATION in cold["Config"]["Labels"]
            and cold["NetworkSettings"]["Networks"][NETWORK]["IPAMConfig"]["IPv4Address"]
            == standby["ips"][name] and original["Id"] != cold["Id"], "unprotected historical Web")
    state = cold["State"]
    require(state["Status"] == "exited" and not state["Running"] and not state["OOMKilled"]
            and state["ExitCode"] == 0 and cold["HostConfig"]["RestartPolicy"]["Name"] == "no",
            "standby never exercised or not safely stopped")
    serving = source(name)
    require(serving["Config"]["Labels"]["org.opencontainers.image.revision"] != item["sha"],
            "baseline revision still serving")
    archive(name, standby)
    archive(name, item)
    if original["State"]["Running"] and not park(name, item):
        return False
    require(source(name)["Id"] == serving["Id"] and identity(name, standby)["Id"] == cold["Id"]
            and not inspect(cold["Id"])["State"]["Running"], "standby changed during retirement")
    return stop_drained(name, item, original)


def stop_drained(name, item, info):
    route = control(str(ROUTERS[name]))
    port = item["port"]
    require(not route["withdrawn"] and route["active"] != port, "cannot retire serving Web")
    if route["requests"].get(str(port)):
        return False
    state = info["State"]
    if state["Status"] == "exited":
        require(state["ExitCode"] == 0 and not state["OOMKilled"]
                and info["HostConfig"]["RestartPolicy"]["Name"] == "no", "unclean prior retirement")
        return True
    require(state["Running"] and state["Pid"] > 1, "not running")
    conn = LocalSocket(f"/proc/{state['Pid']}/root/run/generation/admission.sock")
    try:
        conn.request("POST", "/retire")
        code = conn.getresponse().status
        if code == 409:
            return False
        require(code == 204, "retirement not confirmed")
    finally:
        conn.close()
    observed = control(str(ROUTERS[name]))
    require(observed["active"] == route["active"] and not observed["withdrawn"]
            and not observed["requests"].get(str(port)), "routing changed before retirement")
    cid = info["Id"]
    current = identity(name, item)
    require(current["Id"] == cid and current["State"]["Pid"] == state["Pid"], "candidate changed")
    docker("update", "--restart=no", cid)
    docker("stop", "--timeout=-1", cid, timeout=300)
    final = inspect(cid)
    require(final["State"]["Status"] == "exited" and final["State"]["ExitCode"] == 0
            and not final["State"]["OOMKilled"], "retirement incomplete")
    return True


def sample(name, item):
    candidate = identity(name, item)
    ids = docker("ps", "-q", "--filter", "network=" + NETWORK).split()
    require(ids, "empty bridge")
    entries = {d["Id"]: d for d in json.loads(docker("inspect", *ids))}
    entries[candidate["Id"]] = candidate
    sql = redis = 0
    for d in entries.values():
        env = env_of(d)
        if "SQL_DSN" not in env:
            continue
        size, clients = int(env["SQL_MAX_OPEN_CONNS"]), int(env["REDIS_POOL_SIZE"])
        require(size > 0 and clients > 0, "unbounded pool")
        sql += size * (2 if env.get("LOG_SQL_DSN") else 1)
        sql += 3 if env.get("FDE_REPORT_DSN") else 0
        sql += int(env.get("NODE_TYPE") == "worker" or env.get("SIXONER_USAGE_WORKER") == "true")
        redis += clients
    ports = {int(line.split()[3].rsplit(":", 1)[1]) for line in run("ss", "-H", "-ltn").splitlines()}
    mem = Path("/proc/meminfo").read_text().split("MemAvailable:")[1].split()[0]
    return dict(cpu_milli=int(1000 * (len(os.sched_getaffinity(0)) - os.getloadavg()[0])),
                memory_mb=int(mem) // 1024,
                disk_mb=min(shutil.disk_usage(p).free for p in (DEPLOY, "/var/lib/docker")) // 1048576,
                ports=len(set(range(20000, 30000)) - ports), sql=sql, redis=redis)


def maintenance_admission(name, item, operation, session):
    # Only the verified, still-running generation may participate. A process
    # restart invalidates the pause even when its container ID has not changed.
    require(operation in ("pause", "paused", "resume") and re.fullmatch("[a-f0-9]{32}", session),
            "invalid admission operation")
    marker = trusted(ROOT / "maintenance.json")
    proof = json.loads(marker.read_bytes())
    port = item["port"]
    route = control(str(ROUTERS[name]))
    require(route["withdrawn"] is True and route["active"] == port, "must be withdrawn")
    job = identity(name, item)
    state = job["State"]
    require(state["Running"] and state["Pid"] > 1 and state["Status"] == "running"
            and proof == dict(session=session, node=name, container=job["Id"], started=state["StartedAt"],
                              pid=state["Pid"], port=port, sha=item["sha"]), "maintenance process changed")
    cid = job["Id"]
    policy = job["HostConfig"]["RestartPolicy"]["Name"]
    if operation == "pause" and policy == "unless-stopped":
        docker("update", "--restart=no", cid)
    else:
        require(policy == "no", "automatic restart still enabled")
    current = inspect(cid)
    require(current["State"]["StartedAt"] == state["StartedAt"] and current["State"]["Pid"] == state["Pid"]
            and current["HostConfig"]["RestartPolicy"]["Name"] == "no", "unconfirmed restart barrier")
    conn = LocalSocket(f"/proc/{state['Pid']}/root/run/generation/admission.sock")
    try:
        conn.request("POST", "/" + operation, headers={"X-Maintenance-ID": session})
        code = conn.getresponse().status
        require(code == 204 or (operation != "resume" and code == 202), "unconfirmed application barrier")
    finally:
        conn.close()
    current = inspect(cid)
    require(current["State"]["StartedAt"] == state["StartedAt"] and current["State"]["Pid"] == state["Pid"]
            and current["State"]["Running"] and current["HostConfig"]["RestartPolicy"]["Name"] == "no",
            "process changed during admission control")
    if operation == "resume":
        docker("update", "--restart=unless-stopped", cid)
        require(inspect(cid)["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped", "restore failed")
    return code == 204


def main():
    os.umask(0o077)
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    require(__debug__ and os.geteuid() == 0, "root with checks enabled required")
    parser = argparse.ArgumentParser()
    parser.add_argument("operation", choices=("reserve", "init-archive", "create", "check", "archive",
                                               "warm", "publish", "sample", "retire"))
    parser.add_argument("host", choices=HOSTS)
    parser.add_argument("manifest_or_sha")
    parser.add_argument("port", nargs="?", type=int)
    args = parser.parse_args()
    require(trusted(ROOT / "host").read_text().strip() == args.host, "wrong host")
    if args.operation == "reserve":
        print(reserve(args.host, args.manifest_or_sha, args.port))
        return
    require(args.port is None, "unexpected port")
    raw = args.manifest_or_sha
    release = approved(raw) if re.fullmatch("[a-f0-9]{64}", raw) else json.loads(trusted(Path(raw)).read_bytes())
    require(approved(key(release)) == release, "manifest not approved")
    item = target(release, args.host)
    if args.operation == "init-archive":
        result = archive(args.host, item, initialize=True)
    else:
        result = globals()[args.operation](args.host, item)
    print(result if isinstance(result, str) else json.dumps(result))


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        import traceback
        frame = traceback.extract_tb(error.__traceback__)[-1]
        print(json.dumps({"fault": type(error).__name__, "at": [frame.name, frame.lineno]}))
        raise SystemExit(1)
