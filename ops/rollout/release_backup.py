"""Private, versioned gateway archives. Never rotate the shared backups directory."""

import hashlib
import io
import json
import os
import subprocess
import tarfile
import tempfile
from pathlib import Path

from controller import require, validate
from node import ROOT, SOCKET, control

STORE = ROOT / "backups" / "releases"
REQUIRED = {"release.json", "image.tar", "compose.yaml", "Caddyfile", "runtime.env", "db.env"}


def archive_path(release):
    validate(release)
    require(STORE.resolve() == STORE and STORE.is_dir()
            and STORE.stat().st_mode & 0o077 == 0, "unsafe release backup directory")
    matches = list(STORE.glob(release["sha"] + "-*.tar"))
    if not matches:
        return None
    require(len(matches) == 1, "ambiguous release backup")
    path = matches[0]
    require(path.is_file() and not path.is_symlink() and path.stat().st_nlink == 1
            and path.stat().st_mode & 0o077 == 0, "unsafe release backup")
    with path.open("rb") as f:
        digest = hashlib.file_digest(f, "sha256").hexdigest()
    require(path.name == f"{release['sha']}-{digest}.tar", "release backup checksum mismatch")
    with tarfile.open(path, "r:") as archive:
        files = {entry.name for entry in archive if entry.isfile() and entry.size}
        require(REQUIRED <= files, "incomplete release backup")
        require(json.load(archive.extractfile("release.json")) == release,
                "release backup manifest mismatch")
    return path


def snapshot(release, config):
    """Publish the complete archive atomically on the same filesystem."""
    validate(release)
    require(STORE.resolve() == STORE, "unexpected backup location")
    require(REQUIRED - {"release.json", "image.tar"} <= {src.name for src in config},
            "missing deployment config")
    STORE.mkdir(mode=0o700, exist_ok=True)
    existing = archive_path(release)
    if existing:
        with tarfile.open(existing, "r:") as archive:
            for src in config:
                require(src.is_file() and not src.is_symlink()
                        and archive.extractfile(src.name).read() == src.read_bytes(),
                        "deployment config changed since initial backup")
        return
    with tempfile.TemporaryDirectory(dir=STORE) as tmp:
        image = Path(tmp) / "image.tar"
        subprocess.run(["docker", "image", "save", "-o", str(image),
                        "xingzhi:" + release["version"]], check=True, timeout=300)
        path = Path(tmp) / "backup.tar"
        with path.open("xb") as f:
            os.fchmod(f.fileno(), 0o600)
            with tarfile.open(fileobj=f, mode="w") as archive:
                data = json.dumps(release, sort_keys=True).encode()
                entry = tarfile.TarInfo("release.json")
                entry.mode, entry.size = 0o600, len(data)
                archive.addfile(entry, io.BytesIO(data))
                for src in [*config, image]:
                    require(src.is_file() and not src.is_symlink() and src.stat().st_size,
                            "missing or unsafe backup input")
                    archive.add(src, arcname=src.name, recursive=False)
            f.flush()
            os.fsync(f.fileno())
        with path.open("rb") as f:
            digest = hashlib.file_digest(f, "sha256").hexdigest()
        path.rename(STORE / f"{release['sha']}-{digest}.tar")
        fd = os.open(STORE, os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    require(archive_path(release), "backup not published")


def deployment_files():
    primary = (ROOT / "Caddyfile").exists()
    caddy = ROOT / "Caddyfile" if primary else Path("/opt/starlace-edge/Caddyfile")
    ledger = ROOT / ("data" if primary else "node-data")
    ledgers = [p for p in ledger.glob("ledger-*") if (p / "routes.json").is_file()]
    require(len(ledgers) == 1, "ambiguous gateway config directory")
    return [
        ROOT / "compose.yaml", ROOT / "runtime.env", ROOT / "db.env", caddy,
        ROOT / "rollout/next.conf", Path("/etc/starlace/generation-router.env"),
        *(ledgers[0] / name for name in ("routes.json", "purchase.json", "extra-input.json",
                                        "procurement.json")),
    ]


def rotate(keep, obsolete, plan=None):
    """Verify all three protected archives before planning or committing any removal."""
    live, previous, baseline = keep
    require(baseline.get("baseline") and previous["sha"] in live["compatible"]
            and len({r["sha"] for r in keep}) == 3, "invalid protected releases")
    index = int(not (ROOT / "Caddyfile").exists())
    route = control(SOCKET)
    require(not route["withdrawn"] and route["active"] == live["ports"][index],
            "active version changed")
    for release in keep:
        require(archive_path(release), "required release backup missing")
    paths = []
    for release in obsolete:
        require(not release.get("baseline") and all(release["sha"] != r["sha"] for r in keep)
                and release["ports"][index] != route["active"]
                and not route["requests"].get(str(release["ports"][index])), "backup still needed")
        path = archive_path(release)
        if path:
            paths.append(path)
    names = [p.name for p in paths]
    if plan is None:
        return names
    require(names == plan, "release backup plan changed")
    for path in paths:
        path.unlink()
    return names
