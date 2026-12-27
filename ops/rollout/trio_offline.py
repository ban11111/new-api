"""One offline Web successor. The release host never holds the approval key."""
import hashlib
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import sys
import tempfile

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import require
from trio_manifest import AUX, ROOT, approved, key, target, trusted
from trio_network import write
import trio_stage as stage

NAMESPACE = "xingzhi-offline-web-v1"
MAX_BYTES = 512 * 1024 * 1024


def spare(source):
    # This is a reservation, not a template or an alternative to create's checks.
    path = ROOT / "aux-slot"
    current = key(source)
    with stage.reservations(AUX) as leases:
        active = stage.source(AUX)
        require(active["Id"] == stage.identity(AUX, target(source, AUX))["Id"], "stale slot owner")
        if path.exists():
            prior = json.loads(trusted(path).read_bytes())
            if prior["base"] == current:
                return prior
        used = stage.occupied(AUX)
        free = [ip for ip in stage.pool(AUX) if ip not in used and ip not in leases]
        require(free, "no auxiliary slot")
        port = 20000 + secrets.randbelow(10000)
        while port in source["ports"].values() or any(v["port"] == port for v in leases.values()):
            port = 20000 + secrets.randbelow(10000)
        stage.ensure_slot(port)
        stage.probe(AUX, free[0], active["Image"], stage.env_of(active))
        data = dict(base=current, port=port, ip=free[0])
        write(path, data)
        return data


def check_slot(old, dest, slot):
    require(slot == dict(base=key(old), port=dest["ports"][AUX], ip=dest["ips"][AUX]),
            "wrong auxiliary slot")
    require(old["sha"] in dest["compatible"] and old["sha"] != dest["sha"]
            and all(old.get(k) == dest.get(k) for k in ("routes_sha256", "billing_sha256", "jobs"))
            and not dest["mandatory"], "offline staging requires compatible Web-only update")
    key(dest)


def payload(base, release, digest, size):
    require(type(size) is int and 0 < size <= MAX_BYTES, "invalid archive length")
    return stage.encode(dict(base=base, release=key(release), sha256=digest, size=size))


def verify(body, signature, signers):
    with tempfile.TemporaryDirectory() as directory:
        sig = Path(directory) / "signature"
        sig.write_text(signature)
        stage.run("ssh-keygen", "-Y", "verify", "-f", str(trusted(signers)), "-I", "operator",
                  "-n", NAMESPACE, "-s", str(sig), data=body)


def archive_path(item):
    path = Path(stage.image_reference(item, False)["path"])
    require(path.parent == stage.STORE and path.name.startswith("image-"), "unsupported archive")
    return trusted(path)


def permit(old, dest):
    slot = json.loads(trusted(ROOT / "aux-slot").read_bytes())
    check_slot(old, dest, slot)
    item = target(dest, "vps")
    path = archive_path(item)
    info = dict(base=key(old), size=path.stat().st_size, digest=stage.checksum(path))
    body = payload(info["base"], dest, info["digest"], info["size"])
    info["signature"] = trusted(ROOT / ("permit-" + key(dest))).read_text()
    verify(body, info["signature"], ROOT / "aux-signers")
    return path, info


def send(node, old, dest):
    path, info = permit(old, dest)
    # Stream only the exact signed Docker image. No configuration or env data.
    header = stage.encode(dict(op="catchup", release=dest, **info))
    require(len(header) < 65536, "oversized offline manifest")
    with path.open("rb") as src:
        node.proc.stdin.write(header.decode() + "\n")
        node.proc.stdin.flush()
        require(node.reply() == {"ready": True}, "offline approval rejected")
        while block := src.read(262144):
            node.proc.stdin.buffer.write(block)
        node.proc.stdin.flush()
    require(node.reply() == {"result": key(dest)}, "unconfirmed auxiliary staging")


def receive(req):
    dest = req["release"]
    identifier = key(dest)
    old = approved(req["base"])
    slot = json.loads(trusted(ROOT / "aux-slot").read_bytes())
    check_slot(old, dest, slot)
    body = payload(req["base"], dest, req["digest"], req["size"])
    verify(body, req["signature"], ROOT / "aux-signers")
    require(stage.source(AUX)["Id"] == stage.identity(AUX, target(old, AUX))["Id"], "unexpected source")
    item = target(dest, AUX)
    require(not stage.docker("ps", "-aq", "--filter", f"name=^/{dest['containers'][AUX]}$"),
            "candidate already exists")
    path = trusted(ROOT / "approved", directory=True) / identifier
    if path.exists():
        require(approved(identifier) == dest, "approval mismatch")
    with tempfile.TemporaryFile(dir=ROOT) as image:
        print('{"ready":true}', flush=True)
        signal.alarm(120)
        left = req["size"]
        sha = hashlib.sha256()
        try:
            while left:
                block = sys.stdin.buffer.read(min(left, 262144))
                require(block, "short auxiliary archive")
                image.write(block)
                sha.update(block)
                left -= len(block)
        finally:
            signal.alarm(0)
        require(sha.hexdigest() == req["digest"], "archive hash mismatch")
        image.seek(0)
        stage.verify_oci(image, item)
        image.seek(0)
        subprocess.run(["docker", "image", "load"], stdin=image, stdout=subprocess.DEVNULL,
                       stderr=subprocess.DEVNULL, check=True, timeout=90)
    stage.image_check(item)
    if not path.exists():
        write(path, dest)
        stage.sync_dir(path.parent)
    stage.reserve(AUX, dest["sha"], slot["port"], staging=identifier)
    stage.create(AUX, item)
    return identifier


if __name__ == "__main__":
    # Run on the operator workstation after verifying the coordinator archive.
    manifest, base, digest, size, private_key = sys.argv[1:]
    data = payload(base, json.loads(Path(manifest).read_bytes()), digest, int(size))
    subprocess.run(["ssh-keygen", "-Y", "sign", "-f", private_key, "-n", NAMESPACE],
                   input=data, check=True)
