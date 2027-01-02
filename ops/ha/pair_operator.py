"""Run from the administrator workstation. Only exchange public settings and receipts."""
from contextlib import ExitStack
import argparse
import json
import re
import select
import subprocess

OLD = "vps"
PEER = "vps-contabo"


def line(process):
    if not select.select([process.stdout], [], [], 105)[0]:
        raise RuntimeError("operator response timeout")
    data = process.stdout.readline(16385)
    if not data.endswith(b"\n") or len(data) > 16384:
        raise RuntimeError("operator connection lost")
    return json.loads(data)


def send(process, data):
    process.stdin.write(json.dumps(data).encode() + b"\n")
    process.stdin.flush()


def coordinate(action, session, live):
    if not re.fullmatch("[0-9a-f]{32}", session) or not re.fullmatch("[0-9a-f]{64}", live):
        raise ValueError("invalid handoff identity")
    if action not in ("prepare", "cancel", "enroll", "revoke"):
        raise ValueError("invalid action")
    with ExitStack() as stack:
        procs = {}
        for node in (OLD, PEER):
            p = stack.enter_context(subprocess.Popen(
                ["ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10",
                 "-o", "ServerAliveCountMax=3", node, "sudo", "-n", "python3", "-IB",
                 "/opt/xingzhi/rollout-trio/trio_pair.py", action, session, live],
                stdin=subprocess.PIPE, stdout=subprocess.PIPE))
            stack.callback(p.stdin.close)
            procs[node] = p
        if action == "prepare":
            template = line(procs[OLD])["template"]
            if line(procs[PEER]) != {"ready": True}:
                raise RuntimeError("peer not ready")
            send(procs[PEER], dict(template=template))
            members = {node: line(p)["candidate"] for node, p in procs.items()}
            if (any(member["host"] != node for node, member in members.items())
                    or members[OLD]["release"] != members[PEER]["release"]
                    or members[OLD]["id"] == members[PEER]["id"]):
                raise RuntimeError("inconsistent candidates")
            for p in procs.values():
                send(p, dict(session=session, live=live, members=members))
        elif action in ("enroll", "revoke"):
            pair = line(procs[OLD])["ready"]
            if pair != line(procs[PEER])["ready"] or pair["session"] != session or pair["live"] != live:
                raise RuntimeError("inconsistent handoff receipts")
            for p in procs.values():
                send(p, dict(commit=pair))
        done = dict(prepare="sealed", cancel="cancelled", enroll="enrolled", revoke="revoked")[action]
        for node, p in procs.items():
            if line(p) != {done: True} or p.wait(timeout=15):
                raise RuntimeError("unconfirmed handoff on " + node)
            print(node, done, flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=("prepare", "cancel", "enroll", "revoke"))
    parser.add_argument("session")
    parser.add_argument("live")
    args = parser.parse_args()
    coordinate(args.action, args.session, args.live)
