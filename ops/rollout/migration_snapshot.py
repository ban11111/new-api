"""Primary-only preflight. Only files with permanent receipts participate in rotation."""

import fcntl
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import time
from pathlib import Path


def digest(path):
    if path.is_symlink() or not path.is_file() or path.stat().st_size <= 500:
        raise ValueError("invalid snapshot")
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def capture(path):
    # Use the daily job's exported MVCC snapshot and public encryption recipient.
    sys.path.insert(0, "/usr/local/lib/starlace-r2")
    import snapshot as bk

    bk.check(any(line.split()[1:3] == ["/tmp", "tmpfs"]
                 for line in Path("/proc/mounts").read_text().splitlines()))
    with tempfile.TemporaryDirectory(dir="/tmp") as tmp:
        dump = Path(tmp) / "new_api.dump"
        bk.check(bk.snapshot("new_api", dump))
        bk.cmd([bk.PG / "pg_restore", "--file=/dev/null", dump], stdout=subprocess.DEVNULL)
        with path.open("xb") as out:
            bk.cmd([bk.LIB / "age", "-e", "-R", bk.ETC / "recipient.txt", dump], stdout=out)
        return bk.sha(dump)


def sync(path):
    fd = os.open(path, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def preflight(root, batch, build=capture):
    if not re.fullmatch("[0-9a-f]{40}", batch):
        raise ValueError("invalid migration ID")
    with (root / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        history = []
        batches = []
        for receipt in sorted(root.glob("*.json")):
            if not re.fullmatch(r"[0-9]{10}-[0-9a-f]{40}\.json", receipt.name):
                continue
            batches.append(receipt.stem.split("-")[1])
            info = json.loads(receipt.read_text())
            if info["suffix"] not in (".dump", ".dump.age"):
                raise ValueError("invalid format")
            history.append((receipt.with_suffix(info["suffix"]), info["sha256"]))
        if batch not in batches:
            number = int(history[-1][0].name[:10]) + 1 if history else 1
            prefix = f"{number:010d}-{batch}"
            final = root / (prefix + ".dump.age")
            with tempfile.TemporaryDirectory(dir=root) as tmp:
                payload = Path(tmp) / "payload"
                source = build(payload)
                checksum = digest(payload)
                sync(payload)
                info = dict(created=int(time.time()), suffix=".dump.age", sha256=checksum, dump_sha256=source)
                record = Path(tmp) / "receipt"
                record.write_text(json.dumps(info) + "\n")
                sync(record)
                os.replace(payload, final)
                sync(root)
                if digest(final) != checksum:
                    raise ValueError("snapshot changed after publication")
                os.replace(record, root / (prefix + ".json"))
                sync(root)
            history.append((final, checksum))
            batches.append(batch)
        # Retries never displace another batch or revive a pruned recovery point.
        if batches[-1] != batch:
            raise ValueError("stale migration ID")
        for path, checksum in history[-3:]:
            if digest(path) != checksum:
                raise ValueError("invalid recovery point")
        for path, checksum in history[:-3]:
            if path.exists():
                if digest(path) != checksum:
                    raise ValueError("unexpected snapshot content")
                path.unlink()
        sync(root)


if __name__ == "__main__":
    preflight(Path(os.environ["STATE_DIRECTORY"]), sys.argv[1])
