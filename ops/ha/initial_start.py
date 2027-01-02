"""An offline, single-use start before live adoption. Never enabled at boot."""
import hashlib
import json
import os
from pathlib import Path
import pwd
import stat
import sys
import time

AUTH = Path("/run/xz-fencing/initial-once")


def identity(data, binary, config):
    if (data.resolve() != data or binary.resolve() != binary or config.resolve() != config
            or any(os.path.lexists(data / p) for p in ("postmaster.pid", "recovery.signal", "promote.signal"))
            or (data / "PG_VERSION").read_text().strip() != "16"):
        raise ValueError("unexpected offline cluster")
    return dict(boot=Path("/proc/sys/kernel/random/boot_id").read_text().strip(),
                data=str(data), binary=str(binary), config=str(config),
                control=hashlib.sha256((data / "global/pg_control").read_bytes()).hexdigest(),
                config_digest=hashlib.sha256(config.read_bytes()).hexdigest(),
                standby=(data / "standby.signal").is_file())


def start(ticket=AUTH):
    directory = ticket.parent.lstat()
    info = ticket.lstat()
    if (os.geteuid() or ticket.parent.resolve() != ticket.parent or directory.st_uid
            or directory.st_mode & 0o022 or info.st_uid or not stat.S_ISREG(info.st_mode)
            or info.st_mode & 0o077 or info.st_nlink != 1):
        raise PermissionError("untrusted start ticket")
    grant = json.loads(ticket.read_bytes())
    ticket.unlink()
    expected = grant["identity"]
    data, binary, config = (Path(expected[k]) for k in ("data", "binary", "config"))
    if not 0 <= time.monotonic() - grant["issued"] < 60 or identity(data, binary, config) != expected:
        raise ValueError("expired or changed initial state")
    account = pwd.getpwnam(grant["owner"])
    if not account.pw_uid or data.stat().st_uid != account.pw_uid:
        raise PermissionError("unexpected database owner")
    os.chdir(data)
    os.setgroups([])
    os.setgid(account.pw_gid)
    os.setuid(account.pw_uid)
    os.umask(0o077)
    os.execve(binary, [str(binary), "-D", str(data), "-c", "config_file=" + str(config),
                       "-c", "hba_file=" + str(config.with_name("pg_hba.conf")),
                       "-c", "ident_file=" + str(config.with_name("pg_ident.conf"))],
              dict(PGPASSFILE="/etc/xz-ha-replication/pgpass", PATH=str(binary.parent) + ":/usr/bin:/bin", LC_ALL="C", HOME=account.pw_dir,
                   LD_LIBRARY_PATH=grant["lib"]))


if __name__ == "__main__":
    if len(sys.argv) != 1:
        sys.exit("unexpected arguments")
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from legacy_guard import inspect_host
    if inspect_host():
        sys.exit("independent startup or fixed database route still present")
    start()
