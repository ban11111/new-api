"""Daily-only Redis export. Leave the pinned PG migration exporter unchanged."""
import hashlib
import importlib.util
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile

LIB = Path("/usr/local/lib/starlace-r2")
GUARD = Path("/etc/xz-data-app/redis_guard.py")
PINS = {
    GUARD: "f2e324b9a3dd7b11f484f8646e2953266627314414d1d6a67d8628fa35bf9497",
    LIB / "snapshot.py": "db5f1bdfd5ca864665a423371211d75974d18f481ed1c06c84ff453db6b3a647",
    LIB / "backup.py": "55e9d7a5d9ad6b3bd7c6224ba8b622c3d72a86b735065fb29bf95cab84184a37",
}


def require(ok):
    if not ok:
        raise RuntimeError("backup precondition failed")


def observation(local, leader, fields):
    epoch, host, run_id = leader
    f = fields
    require(f["tcp_port"] == "26380" and f["loading"] == "0"
            and f["aof_enabled"] == "1" and f["aof_last_write_status"] == "ok"
            and f["rdb_last_bgsave_status"] == "ok" and f["master_failover_state"] == "no-failover")
    if host == local:
        require(f["role"] == "master" and f["run_id"] == run_id
                and int(f["min_slaves_good_slaves"]) >= 1)
        offset = int(f["master_repl_offset"])
    else:
        require(f["role"] == "slave" and f["master_host"] == host and f["master_port"] == "26380"
                and f["master_link_status"] == "up" and f["master_sync_in_progress"] == "0"
                and f["slave_priority"] == "100" and f["slave_read_only"] == "1"
                and 0 <= int(f["master_last_io_seconds_ago"]) <= 5)
        offset = int(f["slave_repl_offset"])
    require(offset >= 0 and epoch >= 0)
    return (leader, f["role"], f["run_id"], f["master_replid"]), offset


def consistent(before, after):
    require(before[0] == after[0] and before[1] <= after[1])


def export(guard, bk, dest):
    root = guard.ROOT
    sock = root / "xz-live-redis-v1" / "admin.sock"
    require(sock.resolve() == sock and sock.is_socket() and sock.stat().st_uid == 999)
    require(not os.path.lexists(dest) and dest.parent.stat().st_mode & 0o077 == 0)
    cli = [str(LIB / "redis-cli"), "--no-auth-warning", "--raw", "-s", str(sock)]

    def invoke(user, *args, timeout=6):
        path = root / user
        key = guard.read(path)
        require(path.stat().st_gid == 0 and 32 <= len(key) <= 256
                and key.isprintable() and not any(c.isspace() for c in key))
        return subprocess.run(cli + ["--user", user, *args], capture_output=True, check=True,
                              timeout=timeout, env=dict(bk.ENV, REDISCLI_AUTH=key)).stdout

    def sample():
        leader = guard.choose()
        info = invoke("monitor", "INFO").decode()
        fields = dict(line.split(":", 1) for line in info.splitlines() if ":" in line)
        return observation(guard.LOCAL, leader, fields)

    before = sample()
    invoke("replica", "--rdb", str(dest), timeout=110)
    consistent(before, sample())
    require(dest.is_file() and not dest.is_symlink() and dest.stat().st_uid == 0
            and dest.stat().st_mode & 0o077 == 0)
    data = bk.cmd([LIB / "redis-check-rdb", dest]).decode()
    require("Checksum OK" in data and "RDB looks OK" in data)
    return {k: int(re.search(r"(\d+) " + label, data)[1]) for k, label in
            (("keys", "keys read"), ("expires", "expires"), ("expired_at_check", "already expired"))}


def main(mode):
    require(os.geteuid() == 0 and mode in ("check", "daily"))
    os.umask(0o077)
    for path, digest in PINS.items():
        info = path.lstat()
        require(path.resolve() == path and info.st_uid == 0 and stat.S_ISREG(info.st_mode)
                and not info.st_mode & 0o022 and hashlib.sha256(path.read_bytes()).hexdigest() == digest)
    spec = importlib.util.spec_from_file_location("redis_guard", GUARD)
    guard = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(guard)
    guard.LOCAL = guard.IPS[guard.HOSTS.index("vps-contabo")]
    guard.validate()
    sys.path.insert(0, str(LIB))
    import backup
    bk = backup.bk
    require(Path(bk.__file__) == LIB / "snapshot.py")
    bk.redis_rdb = lambda dest: export(guard, bk, dest)
    if mode == "check":
        require(any(row.split()[1:3] == ["/tmp", "tmpfs"] for row in Path("/proc/mounts").read_text().splitlines()))
        with tempfile.TemporaryDirectory(dir="/tmp") as tmp:
            bk.redis_rdb(Path(tmp) / "dump.rdb")
            print("PASS quorum and local RDB integrity")
        return
    if os.path.lexists("/etc/xz-ha/route.json"):
        sys.path.insert(0, "/opt/xz-ha")
        import backup_guard
        backup_guard.install(bk)
    backup.execute("daily")


if __name__ == "__main__":
    try:
        main(sys.argv[1])
    except Exception as exc:
        tb = exc.__traceback__
        lines = []
        while tb:
            lines.append((Path(tb.tb_frame.f_code.co_filename).name, tb.tb_lineno))
            tb = tb.tb_next
        print("backup failed stage=%s type=%s lines=%s" %
              (getattr(sys.modules.get("snapshot"), "STAGE", "preflight"), type(exc).__name__, lines), file=sys.stderr)
        sys.exit(1)
