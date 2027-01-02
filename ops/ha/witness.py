"""One observer per node. Losing the DCS or seeing any response resets evidence."""

import base64
import errno
import json
import os
import socket
from pathlib import Path
import time

from broker import etcd_client
from fencing import Election, encode
from providers import Instance


def unreachable(address, port):
    try:
        with socket.create_connection((address, port), timeout=0.7):
            return False
    except OSError as exc:
        # Connection refused is evidence that the host is reachable.
        return isinstance(exc, TimeoutError) or exc.errno in (errno.ETIMEDOUT, errno.EHOSTUNREACH)


def observe(election, node, addresses, ports=(15432, 26380)):
    key = encode(election.prefix + "last-writer")
    output = encode(election.prefix + "witness/" + node)
    identity = None
    last = 0
    count = 0
    while True:
        try:
            item, = election.transaction({"success": [{"request_range": {"key": key}}]})[
                "responses"][0]["response_range"]["kvs"]
            record = json.loads(base64.b64decode(item["value"]))
            old = record["node"]
            revision = item["mod_revision"]
            if (old == node or record != election.record(old)
                    or not all(unreachable(addresses[old], port) for port in ports)):
                count = 0
            else:
                now = time.monotonic()
                if identity != (old, revision) or now - last > 6 or not count:
                    identity, count, first = (old, revision), 0, now
                last = now
                count += 1
            if count >= 10 and last - first >= 45:
                vote = dict(observer=node, writer=old, revision=revision, duration=last-first,
                            samples=count, observed=time.time())
                operation = {"request_put": {"key": output, "value": encode(json.dumps(vote))}}
            else:
                operation = {"request_delete_range": {"key": output}}
            election.transaction({"compare": [{"key": key, "target": "MOD", "result": "EQUAL",
                                                "mod_revision": revision}], "success": [operation]})
        except Exception as exc:
            count = 0
            print("no fault attestation:", type(exc).__name__, flush=True)
        time.sleep(2)


if __name__ == "__main__":
    cfg = json.loads((Path(os.environ["CREDENTIALS_DIRECTORY"]) / "witness.json").read_text())
    members = {name: Instance(**spec) for name, spec in cfg["members"].items()}
    txn = etcd_client(Path(os.environ["CREDENTIALS_DIRECTORY"]), cfg["cluster_id"], identity="xz-watch-" + cfg["node"])
    observe(Election(txn, cfg["scope"], cfg["system"], members), cfg["node"], cfg["mesh"])
