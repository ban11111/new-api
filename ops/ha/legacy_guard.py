"""Reject local legacy startup and fixed routes before enrolling an HA node."""

import json
import os
import subprocess
import sys
from pathlib import Path


LEGACY_UNITS = ("starlace-pg-standby.service", "xz-pg-aux.service", "xz-pg-restart.socket",
                "xz-pg-restart@.service")


def legacy_blockers(paths, target, workers):
    for name in LEGACY_UNITS:
        if paths.get(name) not in ("/dev/null", "absent"):
            yield "unmasked " + name
    if paths.get("restart_grant"):
        yield "legacy restart grant"
    if target != "127.0.0.1:25435":
        yield "missing or fixed writer route"
    if any(running or policy != "no" for running, policy in workers):
        yield "active or restartable legacy Worker"


def inspect_host():
    paths = {"restart_grant": os.path.lexists("/etc/xz-pg-restart.json")}
    for name in LEGACY_UNITS:
        path = Path("/etc/systemd/system") / name
        unit = name.replace("@.", "@inspection.")
        state = subprocess.check_output(["/usr/bin/systemctl", "show", "-p", "LoadState",
                                         "-p", "ActiveState", unit], text=True, timeout=2).splitlines()
        if "ActiveState=inactive" not in state:
            continue
        if "LoadState=not-found" in state and not os.path.lexists(path):
            paths[name] = "absent"
        elif "LoadState=masked" in state and path.is_symlink():
            paths[name] = os.readlink(path)
    targets = [line[7:] for line in Path("/etc/xz-data-app/pg.env").read_text().splitlines()
               if line.startswith("TARGET=")]
    ids = subprocess.check_output(["/usr/bin/docker", "ps", "-aq", "--no-trunc", "--filter",
                                   "name=^/xingzhi-data-worker-"], text=True, timeout=3).split()
    workers = []
    for cid in ids:
        raw = subprocess.check_output(["/usr/bin/docker", "inspect", "--format",
                                       "{{.State.Running}} {{.HostConfig.RestartPolicy.Name}}", cid],
                                      text=True, timeout=3)
        running, policy = raw.split()
        workers.append((json.loads(running), policy))
    return list(legacy_blockers(paths, targets[0] if len(targets) == 1 else None, workers))


if __name__ == "__main__":
    blockers = inspect_host()
    for blocker in blockers:
        print("BLOCK", blocker)
    sys.exit(bool(blockers))
