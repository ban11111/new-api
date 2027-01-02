#!/usr/bin/python3
"""Patroni pre_promote hook. Trust only a local privileged fencing broker."""

import json
import secrets
import socket
import struct
import sys
import time


def authorize(scope, candidate, operation="promote", system=None, target=None):
    nonce = secrets.token_hex(32)
    request = {"scope": scope, "candidate": candidate, "nonce": nonce}
    if operation != "promote":
        request["operation"] = operation
    if target is not None:
        request["target"] = target
    if system is not None:
        request["system"] = system
    timeout = 16 if operation == "promote" else 2
    start = time.monotonic()
    with socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET) as client:
        client.settimeout(timeout)
        client.connect("/run/xz-fencing/broker.sock")
        _, uid, _ = struct.unpack(
            "3i", client.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12)
        )
        if uid != 0:
            return False
        client.sendall(json.dumps(request).encode())
        reply, _, flags, _ = client.recvmsg(1024)
        if not reply or flags & socket.MSG_TRUNC or time.monotonic() - start >= timeout:
            return False
        result = json.loads(reply)
        source = result.pop("source", None) if operation in ("source", "backup") else None
        if result != dict(request, decision="granted"):
            return False
        return source if operation in ("source", "backup") else True


if __name__ == "__main__":
    try:
        allowed = len(sys.argv) == 3 and all(sys.argv[1:]) and authorize(*sys.argv[1:])
    except (OSError, ValueError):
        allowed = False
    if not allowed:
        sys.exit("promotion denied: missing independent fencing confirmation")
