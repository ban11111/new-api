"""Require the same verified PostgreSQL writer throughout a Contabo daily export."""
from pre_promote import authorize

HOST = "vps-contabo"
IDENTITY = """SELECT (pg_control_system()).system_identifier::text,
(pg_control_checkpoint()).timeline_id,
(extract(epoch FROM pg_postmaster_start_time())*1000000)::bigint,
pg_is_in_recovery(), current_setting('synchronous_commit')='remote_apply',
EXISTS (SELECT FROM pg_stat_replication WHERE state='streaming' AND sync_state='sync'
        AND ((application_name='vps' AND client_addr='10.79.44.1'::inet)
          OR (application_name='vps-1' AND client_addr='10.79.44.3'::inet)))"""


def validate(row, grant):
    system, timeline, started, recovery, strict, sync = row
    if (grant["system"] != system or not system.isdecimal() or not grant["lease"]
            or int(grant["revision"]) <= 0 or int(timeline) <= 0 or int(started) <= 0):
        raise RuntimeError("unverified database identity")
    if recovery == "t" and grant["leader"] == "vps":
        return True
    if recovery == "f" and grant["leader"] == HOST and strict == sync == "t":
        return False
    raise RuntimeError("unverified database role")


def install(bk):
    original = bk.fresh_replica
    first = None

    def check():
        nonlocal first
        grant = authorize("xz", HOST, "backup")
        if not grant:
            raise RuntimeError("no writer proof")
        raw = bk.cmd(bk.psql("postgres") + ["-c", IDENTITY], timeout=10)
        row = raw.decode().strip().split("|")
        if validate(row, grant):
            original()
        if grant != authorize("xz", HOST, "backup"):
            raise RuntimeError("writer changed during sample")
        current = (grant, row[:4])
        if first is not None and current != first:
            raise RuntimeError("writer changed during export")
        first = current

    bk.fresh_replica = check
