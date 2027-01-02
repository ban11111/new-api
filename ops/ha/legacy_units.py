"""Retire inactive, file-backed systemd units under the maintenance lock."""
import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess

from legacy_guard import LEGACY_UNITS


def inactive(unit):
    template = unit.replace("@.", "@inspection.")
    state = subprocess.check_output(["systemctl", "show", "--value", "-p", "ActiveState", template],
                                    timeout=5, text=True).strip()
    if state != "inactive":
        raise RuntimeError("unit still active: " + unit)
    if "@." in unit:
        active = subprocess.check_output(["systemctl", "list-units", "--no-legend", "--plain",
                                          "--state=active,activating,deactivating,reloading",
                                          unit.replace("@.", "@*.")], timeout=5)
        if active.strip():
            raise RuntimeError("legacy instance still running")


def flush(parent):
    fd = os.open(parent, os.O_DIRECTORY | os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def block(path, store, grant=False):
    # Save the exact inode, including permissions and ACLs. Replacing an
    # installed unit with a symlink is atomic; no unlocked fallback window.
    info = path.lstat()
    if (path.resolve() != path or info.st_uid or not stat.S_ISREG(info.st_mode)
            or info.st_nlink != 1 or info.st_mode & 0o022):
        raise PermissionError("untrusted legacy file")
    if not grant:
        inactive(path.name)
    saved = store / path.name
    os.link(path, saved)
    flush(store)
    if grant:
        path.unlink()
    else:
        tmp = store / (path.name + ".blocked")
        tmp.symlink_to("/dev/null")
        os.replace(tmp, path)
    flush(path.parent)


def snapshot(files):
    result = {}
    for path in files:
        info = path.lstat()
        if (path.resolve() != path or info.st_uid or not stat.S_ISREG(info.st_mode)
                or info.st_nlink != 1 or info.st_mode & 0o022):
            raise PermissionError("untrusted rollback input")
        result[path.name] = dict(digest=hashlib.sha256(path.read_bytes()).hexdigest(),
                                 mode=info.st_mode, gid=info.st_gid, dev=info.st_dev, inode=info.st_ino)
    if not result or len(result) != len(files):
        raise ValueError("empty or duplicate rollback inputs")
    return result


def retire(store):
    if os.geteuid() or store.parent != Path("/etc") or not store.name.startswith("xz-ha-before-"):
        raise PermissionError("private /etc rollback directory required")
    units = Path("/etc/systemd/system")
    grant = Path("/etc/xz-pg-restart.json")
    files = [units / name for name in LEGACY_UNITS if os.path.lexists(units / name)]
    if not files:
        raise RuntimeError("no recognized unit")
    for path in files:
        inactive(path.name)
    if os.path.lexists(grant):
        files.append(grant)
    before = snapshot(files)
    store.mkdir(mode=0o700)
    manifest = store / "manifest"
    with manifest.open("x") as out:
        json.dump(before, out)
        out.flush()
        os.fsync(out.fileno())
    flush(store)
    flush(store.parent)
    for path in files:
        block(path, store, path == grant)
    subprocess.run(["systemctl", "daemon-reload"], check=True, timeout=30)
    for path in files:
        if path == grant:
            if os.path.lexists(path):
                raise RuntimeError("grant reappeared")
            continue
        inactive(path.name)
        name = path.name.replace("@.", "@inspection.")
        if subprocess.check_output(["systemctl", "show", "--value", "-p", "LoadState", name],
                                   text=True, timeout=5).strip() != "masked":
            raise RuntimeError("old service still loadable")
    verify_saved(store, files, grant, before)
    return before


def verify_saved(store, files, grant, before):
    info = store.lstat()
    if (os.geteuid() or not stat.S_ISDIR(info.st_mode) or store.resolve() != store
            or info.st_uid or info.st_mode & 0o077):
        raise PermissionError("untrusted rollback directory")
    if set(p.name for p in store.iterdir()) != set(before) | {"manifest"}:
        raise RuntimeError("incomplete rollback set")
    manifest = store / "manifest"
    if (manifest.is_symlink() or not manifest.is_file() or json.loads(manifest.read_bytes()) != before
            or snapshot([store / path.name for path in files]) != before):
        raise RuntimeError("rollback set differs from original")
    for path in files:
        if path == grant:
            if os.path.lexists(path):
                raise RuntimeError("grant reappeared")
        elif not path.is_symlink() or os.readlink(path) != "/dev/null":
            raise RuntimeError("unit mask changed")
        else:
            inactive(path.name)


def restore_set(store, files, grant, before):
    """Offline file step only. Caller must still hold the pre-write maintenance barrier."""
    verify_saved(store, files, grant, before)
    # Keep masks in place until all inputs are verified. Restore the grant last.
    for path in sorted(files, key=lambda p: p == grant):
        restore_file(path, store / path.name, before[path.name]["digest"])
        flush(store)
    subprocess.run(["systemctl", "daemon-reload"], check=True, timeout=30)
    if snapshot(files) != before:
        raise RuntimeError("restored identity changed")
    for path in files:
        if path != grant:
            inactive(path.name)


def restore_file(path, saved, digest):
    if saved.is_symlink() or hashlib.sha256(saved.read_bytes()).hexdigest() != digest:
        raise RuntimeError("changed rollback file")
    if os.path.lexists(path) and not (path.is_symlink() and os.readlink(path) == "/dev/null"):
        raise RuntimeError("refusing to overwrite an active definition")
    os.replace(saved, path)
    flush(path.parent)
