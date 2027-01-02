"""Verify a migration recovery point exported on the synchronous PG16 replica.

Only the old VPS captures and confirms watermarks. Only the Singapore unit
exports, checks and encrypts data. Neither RPC returns application contents.
"""
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import resource
import secrets
import stat
import subprocess
import sys
import tempfile
import time

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import require
from trio_manifest import MESH, ROOT, approved, key, trusted

STORE = Path("/var/lib/xingzhi-trio-migrations")
LIB = Path("/usr/local/lib/starlace-r2")
ETC = Path("/etc/starlace-r2")
UNIT = "xingzhi-trio-pre-migration@"
WRITER_ADDRESS = MESH["vps"]
WRITER_PORT = 15432
STANDBY_ADDRESS = MESH["vps-contabo"]
CONTROLLED = Path("/etc/xz-ha/worker.json")
SOCKET = "/run/starlace-pg-standby"
SG_RUNTIME = "/opt/xz-pg-live/runtime"
START_WINDOW = 120
MAX_AGE = 900
CLOCK_SKEW = 5
HEX = r"[a-f0-9]{64}"
PROOF_KEYS = {"cluster", "timeline", "lsn", "started", "at", "nonce"}
RECEIPT_KEYS = {"schema", "release", "sha", "proof", "drill", "created", "replay",
                "standby_started", "number", "sha256", "dump_sha256"}
# On a hot standby PostgreSQL never dumps contents of unlogged tables or
# sequences. Check all user namespaces, including those outside public.
COVERED = """NOT EXISTS (
 SELECT FROM pg_catalog.pg_class AS c
 JOIN pg_catalog.pg_namespace AS n ON n.oid=c.relnamespace
 WHERE c.relpersistence='u' AND c.relkind IN ('r','p','S','m','f')
   AND n.nspname NOT IN ('pg_catalog','information_schema')
   AND n.nspname !~ '^pg_(temp|toast)'
)"""
IDENTITY = """(pg_control_system()).system_identifier::text,
 (pg_control_checkpoint()).timeline_id,
 (extract(epoch FROM pg_postmaster_start_time())*1000000)::bigint,
 current_database()='new_api' AND current_setting('server_version_num')::int/10000=16"""


def psql(runtime):
    return ("/usr/sbin/runuser", "-u", "starlacepg", "--", "/usr/bin/env", "-i", "LC_ALL=C",
            "LD_LIBRARY_PATH=" + runtime + "/usr/lib/x86_64-linux-gnu",
            runtime + "/usr/lib/postgresql/16/bin/psql", "-h", SOCKET, "-p", "15432",
            "-U", "postgres", "-d", "new_api")


WRITER_PSQL = psql("/opt/starlace-standby/runtime")
STANDBY_PSQL = psql(SG_RUNTIME)


def query(command, sql):
    statement = "BEGIN READ ONLY; SET LOCAL statement_timeout='3s'; " + sql + "; ROLLBACK;"
    result = subprocess.run([*command, "-XAtqw", "-v", "ON_ERROR_STOP=1", "-c", statement],
                            capture_output=True, stdin=subprocess.DEVNULL, timeout=8)
    require(result.returncode == 0 and not result.stderr.strip(), "database proof unavailable")
    lines = result.stdout.decode().splitlines()
    require(len(lines) == 1, "ambiguous database role")
    return lines[0].split("|")


def lsn(text):
    require(isinstance(text, str) and re.fullmatch("[0-9A-F]{1,8}/[0-9A-F]{1,8}", text),
            "invalid WAL coordinate")
    high, low = text.split("/")
    value = int(high, 16) << 32 | int(low, 16)
    require(value > 0, "empty WAL position")
    return value


def validate_proof(proof, *, lifetime=None):
    require(type(proof) is dict and set(proof) == PROOF_KEYS
            and re.fullmatch("[0-9]{16,21}", proof["cluster"])
            and type(proof["timeline"]) is int and 0 < proof["timeline"] <= 0xFFFFFFFF
            and re.fullmatch("[0-9]{15,18}", proof["started"])
            and type(proof["at"]) is int and proof["at"] > 0
            and re.fullmatch("[a-f0-9]{32}", proof["nonce"]), "invalid writer proof")
    lsn(proof["lsn"])
    if lifetime is not None:
        require(-CLOCK_SKEW <= int(time.time()) - proof["at"] <= lifetime, "writer proof expired")


def writer(*, reverse=False, sender=False):
    standby_name = "xz_contabo"
    address, command = STANDBY_ADDRESS, WRITER_PSQL
    if reverse:
        require(json.loads(trusted(CONTROLLED).read_bytes())["host"] == "vps-contabo", "wrong writer")
        standby_name, address, command = "vps", WRITER_ADDRESS, STANDBY_PSQL
    elif os.path.lexists(CONTROLLED):
        config = json.loads(trusted(CONTROLLED).read_bytes())
        require(config["host"] == "vps", "unexpected migration coordinator")
        standby_name = "vps-contabo"
    fields = query(command, f"""SELECT {IDENTITY}, {COVERED},
      NOT pg_is_in_recovery() AND current_setting('synchronous_commit')='remote_apply',
      pg_current_wal_flush_lsn(), replay_lsn, (extract(epoch FROM backend_start)*1000000)::bigint
      FROM pg_stat_replication
      WHERE application_name='{standby_name}' AND client_addr='{address}'::inet
      AND sync_state='sync' AND state='streaming'""")
    cluster, timeline, started, correct_db, covered, active, position, replay, connected = fields
    require(correct_db == covered == active == "t", "unsuitable writer or unlogged user data")
    lsn(position)
    lsn(replay)
    identity = dict(cluster=cluster, timeline=int(timeline), started=started, lsn=position)
    if sender:
        return identity, replay, connected
    return identity, replay


def watermark(read=None):
    proof, _ = (read or writer)()
    proof.update(at=int(time.time()), nonce=secrets.token_hex(16))
    validate_proof(proof)
    return proof


def standby(proof, *, wait=0, coordinator=False):
    command, address = STANDBY_PSQL, WRITER_ADDRESS
    if coordinator:
        command, address = WRITER_PSQL, STANDBY_ADDRESS
    elif os.path.lexists(CONTROLLED) and query(command, "SELECT pg_is_in_recovery()") == ["f"]:
        # The exporter remains on Contabo. Bind both barriers to the same synchronous sender.
        deadline = time.monotonic() + wait
        while True:
            current, replay, connected = writer(reverse=True, sender=True)
            require(all(current[k] == proof[k] for k in ("cluster", "timeline", "started"))
                    and lsn(current["lsn"]) >= lsn(replay), "snapshot writer changed")
            if lsn(replay) >= lsn(proof["lsn"]):
                return connected, replay
            require(time.monotonic() < deadline, "synchronous replica behind watermark")
            time.sleep(0.25)
    deadline = time.monotonic() + wait
    while True:
        fields = query(command, f"""SELECT {IDENTITY}, {COVERED},
          pg_is_in_recovery() AND NOT pg_is_wal_replay_paused(),
          received_tli, pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn()
          FROM pg_stat_wal_receiver
          WHERE status='streaming' AND sender_host='{address}' AND sender_port={WRITER_PORT}""")
        cluster, timeline, started, correct_db, covered, active, received_tli, received, replay = fields
        require(cluster == proof["cluster"] and int(timeline) == int(received_tli) == proof["timeline"]
                and correct_db == covered == active == "t" and lsn(received) >= lsn(replay),
                "standby identity, role or coverage changed")
        if lsn(replay) >= lsn(proof["lsn"]):
            return started, replay
        require(time.monotonic() < deadline, "standby behind writer watermark")
        time.sleep(0.25)


def authorize(release, proof, drill):
    validate_proof(proof, lifetime=MAX_AGE)
    require(type(drill) is bool and (drill or release["mandatory"] is True), "migration not authorized")
    identifier = key(release)
    require(approved(identifier) == release, "migration approval changed")
    return identifier


def validate_receipt(receipt):
    require(type(receipt) is dict and set(receipt) == RECEIPT_KEYS, "invalid snapshot record")
    validate_proof(receipt["proof"])
    require(type(receipt["schema"]) is int and receipt["schema"] == 1
            and type(receipt["number"]) is int and 0 < receipt["number"] <= 9999999999
            and type(receipt["drill"]) is bool and type(receipt["created"]) is int
            and -CLOCK_SKEW <= receipt["created"] - receipt["proof"]["at"] <= MAX_AGE
            and receipt["created"] <= int(time.time()) + CLOCK_SKEW
            and re.fullmatch("[0-9]{15,18}", receipt["standby_started"])
            and re.fullmatch("[a-f0-9]{40}", receipt["sha"])
            and all(re.fullmatch(HEX, receipt[k]) for k in ("release", "sha256", "dump_sha256"))
            and lsn(receipt["replay"]) >= lsn(receipt["proof"]["lsn"]), "invalid migration receipt")


def match(release, proof, receipt, drill):
    identifier = authorize(release, proof, drill)
    validate_receipt(receipt)
    require(receipt["proof"] == proof and receipt["release"] == identifier
            and receipt["sha"] == release["sha"] and receipt["drill"] is drill,
            "snapshot belongs to another attempt")


def confirm(release, proof, receipt, *, drill=False, read=None):
    match(release, proof, receipt, drill)
    deadline = time.monotonic() + 12
    while True:
        current, replay = (read or writer)()
        require(all(current[k] == proof[k] for k in ("cluster", "timeline", "started"))
                and lsn(current["lsn"]) >= lsn(receipt["replay"]), "writer changed during snapshot")
        if lsn(replay) >= lsn(receipt["replay"]):
            validate_proof(proof, lifetime=MAX_AGE)
            return True
        require(time.monotonic() < deadline, "writer has not confirmed replay")
        time.sleep(0.25)


def digest(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def library():
    # Use the same authenticated recipient and tested exporter as the daily
    # backup. No S3 credentials, network clients or private identities needed.
    metadata = json.loads(trusted(ETC / "sg-deployment.json").read_bytes())
    script = LIB / "snapshot.py"
    for path in (script, LIB / "age", ETC / "recipient.txt"):
        s = path.lstat()
        require(path.resolve() == path and stat.S_ISREG(s.st_mode) and s.st_uid == 0
                and not s.st_mode & 0o022 and s.st_nlink == 1
                and metadata[str(path)] == [digest(path), stat.S_IMODE(s.st_mode)], "backup library changed")
    require(re.fullmatch(rb"age1[a-z0-9]+", (ETC / "recipient.txt").read_bytes().strip()),
            "invalid age recipient")
    require(digest(script) == "db5f1bdfd5ca864665a423371211d75974d18f481ed1c06c84ff453db6b3a647",
            "recheck the backup exporter contract")
    spec = importlib.util.spec_from_file_location("starlace_snapshot", script)
    bk = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(bk)
    require(bk.LIB == LIB and bk.ETC == ETC and bk.SOCKET == SOCKET
            and bk.PG == Path(SG_RUNTIME + "/usr/lib/postgresql/16/bin")
            and bk.PG_LIB == "LD_LIBRARY_PATH=" + SG_RUNTIME + "/usr/lib/x86_64-linux-gnu",
            "unexpected replica runtime")
    # The exporter's DIGEST_SQL runs inside the same REPEATABLE READ transaction
    # that holds pg_export_snapshot(). Check coverage there as well as on each
    # host before/after export. Modify only this process's private module copy.
    bk.DIGEST_SQL = "SELECT json_build_object('trio_covered'," + COVERED + ");\n" + bk.DIGEST_SQL
    daily = bk.snapshot

    def checked_export(db, destination):
        rows = daily(db, destination)
        return len(rows) > 1 and rows[0] == {"trio_covered": True}

    bk.snapshot = checked_export
    return bk


def tmpfs():
    entries = [line.split() for line in Path("/proc/mounts").read_text().splitlines()]
    require(any(row[1:3] == ["/tmp", "tmpfs"] for row in entries), "private dump tmpfs unavailable")
    return Path("/tmp")


def capture(path):
    bk = library()
    with tempfile.TemporaryDirectory(dir=tmpfs()) as tmp:
        dump = Path(tmp) / "new_api.dump"
        require(bk.snapshot("new_api", dump), "MVCC export incomplete")
        require(trusted(dump).stat().st_size > 500, "missing plaintext dump")
        # Read the complete archive, not just the table of contents.
        subprocess.run(["/usr/bin/env", bk.PG_LIB, bk.PG / "pg_restore", "--file=/dev/null", dump],
                       check=True, timeout=150, stdin=subprocess.DEVNULL,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        checksum = digest(dump)
        with path.open("xb") as output:
            os.fchmod(output.fileno(), 0o600)
            subprocess.run([bk.LIB / "age", "-e", "-R", bk.ETC / "recipient.txt", dump],
                           check=True, timeout=160, stdin=subprocess.DEVNULL,
                           stdout=output, stderr=subprocess.DEVNULL)
            output.flush()
            os.fsync(output.fileno())
        return checksum


def encrypted_digest(path):
    require(trusted(path).stat().st_size > 500, "empty encrypted snapshot")
    with path.open("rb") as f:
        require(f.readline(64) == b"age-encryption.org/v1\n", "not an age envelope")
    return digest(path)


def sync(path):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def write_record(path, record):
    with path.open("x", encoding="utf-8") as f:
        os.fchmod(f.fileno(), 0o600)
        json.dump(record, f, sort_keys=True)
        f.write("\n")
        f.flush()
        os.fsync(f.fileno())


def directory(drill, create=False):
    folder = STORE / ("drill" if drill else "official")
    if create:
        STORE.mkdir(mode=0o700, exist_ok=True)
    trusted(STORE, directory=True)
    if create:
        folder.mkdir(mode=0o700, exist_ok=True)
        sync(STORE)
    return trusted(folder, directory=True)


def history(folder, drill):
    records = []
    for path in sorted(folder.glob("*.json")):
        record = json.loads(trusted(path).read_bytes())
        validate_receipt(record)
        number = len(records) + 1
        require(record["drill"] is drill and record["number"] == number
                and path.stem == f"{number:010d}-" + record["proof"]["nonce"], "snapshot history gap")
        records.append((path.with_suffix(".dump.age"), record))
    return records


def verify_records(folder, release, proof, drill):
    records = history(folder, drill)
    require(records, "snapshot receipt missing")
    latest = records[-1][1]
    match(release, proof, latest, drill)
    for path, entry in records[-(1 if drill else 3):]:
        require(encrypted_digest(path) == entry["sha256"], "snapshot integrity check failed")
    started, position = standby(proof)
    require(started == latest["standby_started"] and lsn(position) >= lsn(latest["replay"]),
            "replica changed since export")
    return latest


def verify(release, proof, *, drill=False):
    authorize(release, proof, drill)
    folder = directory(drill)
    with trusted(folder / "lock").open("rb") as lock:
        fcntl.flock(lock, fcntl.LOCK_SH)
        return verify_records(folder, release, proof, drill)


def preflight(release, proof, *, drill=False):
    """Run inside the Singapore snapshot unit. Receipts are permanent."""
    identifier = authorize(release, proof, drill)
    folder = directory(drill, create=True)
    fd = os.open(folder / "lock", os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "rb+") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        records = history(folder, drill)
        for path, previous in records:
            if previous["proof"]["nonce"] == proof["nonce"]:
                require(previous == records[-1][1], "superseded snapshot")
                return verify_records(folder, release, proof, drill)
        validate_proof(proof, lifetime=START_WINDOW)
        if records:
            require(proof["at"] >= records[-1][1]["proof"]["at"], "older proof than existing snapshot")
        for path, entry in records[-(1 if drill else 3):]:
            require(encrypted_digest(path) == entry["sha256"], "previous recovery point invalid")
        number = len(records) + 1
        prefix = f"{number:010d}-" + proof["nonce"]
        final = folder / (prefix + ".dump.age")
        record = folder / (prefix + ".json")
        # No transaction snapshot may be opened before this replay barrier.
        started, replay = standby(proof, wait=20)
        with tempfile.TemporaryDirectory(dir=folder) as tmp:
            payload = Path(tmp) / "payload"
            plain = capture(payload)
            checksum = encrypted_digest(payload)
            end, position = standby(proof)
            require(started == end and lsn(position) >= lsn(replay), "replica changed during export")
            receipt = dict(schema=1, release=identifier, sha=release["sha"], proof=proof,
                           drill=drill, created=int(time.time()), replay=replay, standby_started=started,
                           number=number, sha256=checksum, dump_sha256=plain)
            match(release, proof, receipt, drill)
            doc = Path(tmp) / "receipt"
            write_record(doc, receipt)
            # A prior interruption between payload and receipt may leave one
            # uncommitted file for this exact nonce. Never overwrite a receipt.
            require(not os.path.lexists(record), "receipt conflict")
            if os.path.lexists(final):
                trusted(final)
            os.replace(payload, final)
            sync(folder)
            require(encrypted_digest(final) == checksum, "snapshot changed after publication")
            os.rename(doc, record)
            sync(folder)
        result = verify_records(folder, release, proof, drill)
        # Only this series' own verified superseded data may be pruned.
        # The drill series never consumes or rotates the official series.
        keep = 1 if drill else 3
        for path, entry in records[:max(0, number - keep)]:
            if os.path.lexists(path):
                require(encrypted_digest(path) == entry["sha256"], "superseded recovery point changed")
                path.unlink()
        sync(folder)
        return result


def request_path(nonce):
    require(re.fullmatch("[a-f0-9]{32}", nonce), "invalid snapshot request ID")
    folder = trusted(STORE, directory=True) / "requests"
    return trusted(folder, directory=True) / (nonce + ".json")


def snapshot(release, proof, *, drill=False):
    """Called only by the restricted Singapore node RPC, under the rollout lock."""
    identifier = authorize(release, proof, drill)
    require(trusted(ROOT / "host").read_text().strip() == "vps-contabo", "wrong snapshot node")
    STORE.mkdir(mode=0o700, exist_ok=True)
    folder = trusted(STORE, directory=True) / "requests"
    folder.mkdir(mode=0o700, exist_ok=True)
    request = request_path(proof["nonce"])
    payload = dict(release=identifier, proof=proof, drill=drill)
    if os.path.lexists(request):
        require(json.loads(trusted(request).read_bytes()) == payload, "conflicting migration request")
    else:
        with tempfile.TemporaryDirectory(dir=folder) as tmp:
            document = Path(tmp) / "request"
            write_record(document, payload)
            os.link(document, request)
        sync(folder)
    unit = UNIT + proof["nonce"] + ".service"
    subprocess.run(["/usr/bin/systemctl", "start", unit], check=True, timeout=745,
                   stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    result = subprocess.run(["/usr/bin/systemctl", "show", "-p", "Result", "--value", unit],
                            check=True, capture_output=True, timeout=8)
    require(result.stdout.strip() == b"success", "snapshot unit unsuccessful")
    receipt = verify(release, proof, drill=drill)
    request.unlink()
    sync(folder)
    return receipt


def main(nonce):
    os.umask(0o077)
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    require(__debug__ and os.geteuid() == 0 and os.environ.get("STATE_DIRECTORY") == str(STORE)
            and trusted(ROOT / "host").read_text().strip() == "vps-contabo", "wrong execution context")
    request = json.loads(trusted(request_path(nonce)).read_bytes())
    require(set(request) == {"release", "proof", "drill"} and request["proof"]["nonce"] == nonce,
            "snapshot request changed")
    preflight(approved(request["release"]), request["proof"], drill=request["drill"])


if __name__ == "__main__":
    try:
        main(sys.argv[1])
    except Exception as exc:
        # Neither database messages nor exporter output belongs in the journal.
        import traceback
        frame = traceback.extract_tb(exc.__traceback__)[-1]
        print("Snapshot refused", type(exc).__name__, frame.name, frame.lineno, file=sys.stderr)
        raise SystemExit(1)
