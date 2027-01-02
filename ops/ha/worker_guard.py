#!/usr/bin/python3
"""Run a foreground worker only alongside the local Patroni primary.

Requires a node-local Postgres DSN. A cross-node proxy could let a stale
worker claim the new primary's lock. Fencing remains mandatory.
"""

import http.client
import json
import os
import signal
import subprocess
import sys
import time
from urllib.parse import urlsplit

from pre_promote import authorize


def primary(name):
    client = http.client.HTTPConnection("127.0.0.1", 8008, timeout=1)
    try:
        client.request("GET", "/primary")
        response = client.getresponse()
        if response.status != 200:
            return False
        status = json.loads(response.read(16384))
        return (
            status["role"] == "primary"
            and status["state"] == "running"
            and status["patroni"]["name"] == name
            and not status.get("pause")
            and not status.get("failsafe_mode_is_active")
        )
    except (OSError, http.client.HTTPException, KeyError, ValueError, TypeError):
        return False
    finally:
        client.close()


def supervise(scope, name, executable):
    stopping = False

    def stop(*_):
        nonlocal stopping
        stopping = True

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    dsn = urlsplit(os.environ["SQL_DSN"])
    if (
        dsn.scheme not in ("postgresql", "postgres")
        or dsn.hostname is not None or dsn.port is not None
        or dsn.query != "sslmode=disable&host=%2Frun%2Fxz-worker-pg&port=15432"
        or os.environ.get("NODE_TYPE") != "worker"
        or os.environ.get("LOG_SQL_DSN", "") not in ("", os.environ["SQL_DSN"])
    ):
        sys.exit("worker requires a local database")
    child = None
    try:
        while not stopping:
            if child and child.poll() is not None:
                sys.exit("worker exited, check dependencies before restarting")
            try:
                permitted = primary(name) and authorize(scope, name, "worker") and primary(name)
            except (OSError, ValueError):
                permitted = False
            if permitted:
                if child is None and not stopping:
                    child = subprocess.Popen([executable])
            elif child:
                child.terminate()
                child.wait()
                child = None
            time.sleep(1)
    finally:
        if child and child.poll() is None:
            child.terminate()
            child.wait()


if __name__ == "__main__":
    supervise(*sys.argv[1:])
