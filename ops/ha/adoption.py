"""Bind one live-adoption attempt to the current postmaster and boot."""
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import time

TICKET = Path("/run/xz-fencing/adopt-once")


def live_identity(data, binary):
    lines = (data / "postmaster.pid").read_text().splitlines()
    pid = int(lines[0])
    if pid <= 1 or Path(lines[1]).resolve() != data.resolve() or lines[7].strip() != "ready":
        raise ValueError("postmaster not ready")
    proc = Path("/proc", str(pid))
    owner = data.stat().st_uid
    if not owner or proc.stat().st_uid != owner:
        raise ValueError("postmaster owner mismatch")
    try:
        same = (proc / "exe").samefile(binary)
    except PermissionError:
        # A restricted administrator may only inspect as the database owner.
        if os.geteuid() != 0:
            raise
        subprocess.run([sys.executable, "-IB", "-c",
                        "import os,sys;sys.exit(not os.path.samefile(sys.argv[1],sys.argv[2]))",
                        str(proc / "exe"), str(binary)], user=owner, group=data.stat().st_gid,
                       extra_groups=[], check=True, timeout=2, env={}, stderr=subprocess.DEVNULL)
    else:
        if not same:
            raise ValueError("postmaster executable mismatch")
    return dict(boot=Path("/proc/sys/kernel/random/boot_id").read_text().strip(), pid=pid,
                ticks=(proc / "stat").read_text().rsplit(")", 1)[1].split()[19],
                started=lines[2], data=str(data.resolve()))


def consume(request, system, ticket=TICKET):
    info = ticket.lstat()
    if (info.st_uid != 0 or not stat.S_ISREG(info.st_mode) or info.st_mode & 0o077
            or info.st_nlink != 1 or ticket.parent.stat().st_uid or ticket.parent.stat().st_mode & 0o022):
        return False
    grant = json.loads(ticket.read_bytes())
    ticket.unlink()
    if not 0 <= time.monotonic() - grant["issued"] < 60:
        return False
    return (request["system"] == system == grant["system"]
            and request["scope"] == grant["scope"] and request["candidate"] == grant["node"]
            and request["target"] == grant["identity"]
            and grant["identity"] == live_identity(Path(grant["identity"]["data"]), grant["binary"]))
