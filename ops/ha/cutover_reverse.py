"""Reverse WAL test with all three original postmasters still running."""
import os
from pathlib import Path
import subprocess
import tempfile
import time

from controller import require
from trio_manifest import MAIN, AUX, MESH
import trio_jobs as jobs
from legacy_units import block, inactive, flush, restore_file, snapshot
from reverse_stream import position

OLD = jobs.OLD
SG = MAIN[0]
GRANT = Path("/etc/xz-pg-restart.json")
HBA = Path("/etc/starlace-standby/postgres/pg_hba.conf")
PREFIX = "".join(f"hostssl replication starlace_stream {MESH[n]}/32 scram-sha-256\n"
                 for n in (OLD, AUX)).encode()


def install(path, current, content):
    info = path.lstat()
    require(path.resolve() == path and path.is_file() and info.st_uid == 0 and not info.st_mode & 0o022
            and info.st_nlink == 1 and path.read_bytes() == current, "changed configuration")
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(content)
        f.flush()
        os.fchown(f.fileno(), 0, info.st_gid)
        os.fchmod(f.fileno(), info.st_mode & 0o777)
        os.fsync(f.fileno())
    os.replace(f.name, path)
    flush(path.parent)
    require(path.read_bytes() == content, "configuration replacement failed")


def hba(opened):
    expected = 2 if opened else 0
    result = jobs.query("postgres", f"""
        SELECT pg_is_in_recovery() AND NOT pg_is_wal_replay_paused()
         AND NOT EXISTS(SELECT FROM pg_hba_file_rules WHERE error IS NOT NULL)
         AND (SELECT count(*) FROM pg_hba_file_rules
               WHERE type LIKE 'host%' AND auth_method <> 'reject')={expected}
         AND (SELECT count(*) FROM pg_hba_file_rules WHERE type='hostssl'
               AND database=ARRAY['replication'] AND user_name=ARRAY['starlace_stream']
               AND address IN ('10.79.44.1','10.79.44.3') AND netmask='255.255.255.255'
               AND auth_method='scram-sha-256')={expected}
    """, node=SG)
    require(result == "t", "unexpected standby access rules")


def reload_hba(opened):
    hba(opened)
    before = jobs.query("postgres", "SELECT pg_conf_load_time()", node=SG)
    require(jobs.query("postgres", "SELECT pg_reload_conf()", node=SG) == "t", "reload refused")
    for _ in range(20):
        if jobs.query("postgres", "SELECT pg_conf_load_time()", node=SG) != before:
            hba(opened)
            return
        time.sleep(0.1)
    raise RuntimeError("standby reload unconfirmed")


def watermark():
    jobs.postgres(False)
    require(jobs.query("postgres", jobs.READER_SQL) == "t|t|t|0|0", "reader still active")
    value = jobs.query("postgres", """SELECT pg_current_wal_flush_lsn()
       WHERE NOT EXISTS(SELECT FROM pg_prepared_xacts)
       AND NOT EXISTS(SELECT FROM pg_stat_activity WHERE backend_type='client backend'
                        AND pid<>pg_backend_pid())
       AND (SELECT count(*) FROM pg_stat_replication WHERE state='streaming' AND
         (application_name,client_addr) IN (('xz_contabo','10.79.44.2'::inet),
                                           ('xz_aux','10.79.44.3'::inet)))=2""")
    require(position(value) > 8192, "invalid reverse watermark")
    return value


def prove(name, system, lsn):
    require(name in (OLD, AUX) and not os.path.lexists(GRANT) and position(lsn) > 8192,
            "unexpected reverse client")
    owner = "starlacepg" if name == OLD else "xzpgaux"
    result = subprocess.run(["runuser", "-u", owner, "--", "env", "-i", "LC_ALL=C",
                             "/opt/xz-quorum/patroni/bin/python", "-IB", "/opt/xz-ha/reverse_stream.py",
                             name, system, lsn], capture_output=True, timeout=16, stdin=subprocess.DEVNULL)
    require(result.returncode == 0 and result.stdout == b"verified\n", "reverse stream failed")


class Reverse:
    def __init__(self, name, session, before):
        self.name = name
        self.store = Path("/etc/xz-reverse-" + session)
        self.grant = before.get(GRANT.name)
        self.original = HBA.read_bytes() if name == SG else None
        if name == SG:
            hba(False)

    def revoke(self):
        require(self.name in MAIN and snapshot([GRANT])[GRANT.name] == self.grant, "wrong grant")
        if self.name == SG:
            subprocess.run(["systemctl", "stop", "xz-pg-restart.socket"], check=True, timeout=15)
            inactive("xz-pg-restart.socket")
            inactive("xz-pg-restart@.service")
        self.store.mkdir(mode=0o700)
        flush(self.store.parent)
        block(GRANT, self.store, grant=True)
        self.revoked()

    def revoked(self):
        require(not os.path.lexists(GRANT) and snapshot([self.store / GRANT.name])[GRANT.name] == self.grant,
                "legacy authorization changed")
        if self.name == SG:
            inactive("xz-pg-restart.socket")
            inactive("xz-pg-restart@.service")

    def open(self, lsn):
        require(self.name == SG and position(lsn) > 8192, "standby only")
        self.revoked()
        hba(False)
        require(jobs.query("postgres", f"""SELECT pg_last_wal_replay_lsn()>='{lsn}' AND
                pg_last_wal_receive_lsn()>=pg_last_wal_replay_lsn() AND
                EXISTS(SELECT FROM pg_stat_wal_receiver WHERE status='streaming'
                AND sender_host='10.79.44.1' AND sender_port=15432 AND received_tli=2)""", node=SG) == "t",
                "replication not caught up")
        with (self.store / "original.hba").open("xb") as out:
            out.write(self.original)
            out.flush()
            os.fsync(out.fileno())
        flush(self.store)
        install(HBA, self.original, PREFIX + self.original)
        reload_hba(True)

    def seal(self):
        require(self.name == SG, "standby only")
        self.revoked()
        if HBA.read_bytes() != self.original:
            require((self.store / "original.hba").read_bytes() == self.original, "missing original HBA")
            install(HBA, PREFIX + self.original, self.original)
        reload_hba(False)
        require(jobs.query("postgres", "SELECT count(*) FROM pg_stat_replication", node=SG) == "0",
                "unexpected sender remains")

    def restore(self):
        # Only called before any original postmaster was stopped, with the
        # original process IDs, closed HBA and both reverse clients verified gone.
        self.revoked()
        if self.name == SG:
            hba(False)
            require(HBA.read_bytes() == self.original, "standby not sealed")
        else:
            watermark()
        restore_file(GRANT, self.store / GRANT.name, self.grant["digest"])
        flush(self.store)
        require(snapshot([GRANT])[GRANT.name] == self.grant, "grant changed")
        if self.name == SG:
            subprocess.run(["systemctl", "start", "xz-pg-restart.socket"], check=True, timeout=15)
        else:
            subprocess.run(["runuser", "-u", "starlacepg", "--", "/usr/bin/python3", "-IB",
                            "/usr/local/libexec/xz-pg-restart.py", "live"], timeout=12, check=True,
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def relays(name, enable):
    names = ["xz-data-pg"] + (["xz-data-fde"] if name in MAIN else [])
    sockets = [unit + ".socket" for unit in names]
    if enable:
        subprocess.run(["systemctl", "start", *sockets], check=True, timeout=20)
        for unit in sockets:
            subprocess.run(["systemctl", "is-active", "--quiet", unit], check=True, timeout=5)
        return
    subprocess.run(["systemctl", "stop", *sockets], check=True, timeout=30)
    for unit in names:
        inactive(unit + ".socket")
        inactive(unit + ".service")


def quiet():
    require(jobs.query("postgres", """SELECT NOT EXISTS(SELECT FROM pg_stat_activity
        WHERE backend_type='client backend' AND pid<>pg_backend_pid()
        AND (state IS DISTINCT FROM 'idle' OR xact_start IS NOT NULL))
        AND NOT EXISTS (SELECT FROM pg_prepared_xacts)""") == "t", "database still busy")
