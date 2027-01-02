"""Prove the reverse physical replication path without a slot, promotion or write."""
from contextlib import closing
from pathlib import Path
import os
import re
import select
import sys
import time


def position(lsn):
    if not re.fullmatch("[0-9A-F]{1,8}/[0-9A-F]{1,8}", lsn):
        raise ValueError("invalid LSN")
    hi, lo = lsn.split("/")
    return int(hi, 16) << 32 | int(lo, 16)


def verify(data, host, port, user, roots, password_file, system, timeline, lsn):
    import psycopg2
    from psycopg2.extras import PhysicalReplicationConnection

    # Compare an entire completed WAL page immediately below the agreed replay
    # watermark. Never emit page contents, passwords or libpq diagnostics.
    start = position(lsn) // 8192 * 8192 - 8192
    if start < 0 or not 0 < timeline < 2**32:
        raise ValueError("invalid physical position")
    filename = f"{timeline:08X}{start >> 32:08X}{(start >> 24) & 255:08X}"
    with (data / "pg_wal" / filename).open("rb") as wal:
        wal.seek(start % (16 * 1024 * 1024))
        page = wal.read(8192)
    if len(page) != 8192 or int.from_bytes(page[8:16], "little") != start:
        raise ValueError("local WAL page not available")
    with closing(psycopg2.connect(connection_factory=PhysicalReplicationConnection,
                 host=host, port=port, user=user, connect_timeout=4, sslmode="verify-full",
                 sslrootcert=str(roots), passfile=str(password_file), application_name="xz_reverse_check",
                 gssencmode="disable")) as conn:
        if not conn.info.ssl_in_use or conn.server_version != 160016:
            raise ValueError("unexpected replication transport")
        with closing(conn.cursor()) as cursor:
            cursor.execute("IDENTIFY_SYSTEM")
            sid, tli, remote, db = cursor.fetchone()
            if (str(sid) != system or int(tli) != timeline or db is not None
                    or position(remote) < position(lsn)):
                raise ValueError("unexpected replication source")
            cursor.start_replication(start_lsn=start, timeline=timeline)
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                msg = cursor.read_message()
                if msg is None:
                    select.select([cursor], [], [], 0.2)
                    continue
                if msg.data_start != start or msg.payload[:8192] != page:
                    raise ValueError("different WAL page")
                return
            raise TimeoutError("replication stream stalled")


if __name__ == "__main__":
    try:
        node, system_id, watermark = sys.argv[1:]
        path = {"vps": "/var/lib/starlace-standby/postgres", "vps-1": "/var/lib/xz-pg-aux/data"}[node]
        if not os.geteuid() or os.geteuid() != Path(path).stat().st_uid:
            raise PermissionError("database owner required")
        verify(Path(path), "10.79.44.2", 15432, "starlace_stream", "/etc/xz-ha-replication/roots.pem",
               "/etc/xz-ha-replication/pgpass", system_id, 2, watermark)
    except Exception as error:
        sys.exit("reverse replication refused: " + type(error).__name__)
    print("verified")
