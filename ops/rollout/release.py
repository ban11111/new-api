"""Operator CLI for a single coordinator with SSH access to both nodes."""

import argparse
import contextlib
import json
import selectors
import subprocess
import sys
import time
from pathlib import Path

from traffic import Throttled, Unhealthy, Unsafe

from controller import Controller, Journal, capacity, require, target, validate


class LockBusy(Unsafe):
    pass


class StandbyFailed(Unsafe):
    pass


class Remote:
    def __init__(self, host, server=False):
        self.server = server
        self.host = host

    def command(self):
        if self.server:
            if self.host == "vps-1":
                return [
                    "flock", "-n", "-E", "200", "/opt/xingzhi/.codex-gateway.lock",
                    "python3", "-uB", "/opt/xingzhi/rollout/node.py",
                ]
            require(self.host == "vps", "unexpected peer")
            return [
                "ssh", "-T", "-F", "/dev/null", "-o", "BatchMode=yes",
                "-o", "StrictHostKeyChecking=yes", "-o", "IdentitiesOnly=yes",
                "-o", "UserKnownHostsFile=/var/lib/xingzhi-release/known_hosts",
                "-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=10",
                "-o", "ServerAliveCountMax=3", "-i", "/var/lib/xingzhi-release/peer",
                "root@10.79.43.2", "node",
            ]
        return [
            "ssh",
            "-T",
            "-o",
            "ControlMaster=auto",
            "-o",
            "ControlPersist=120",
            "-o",
            "ControlPath=~/.ssh/xz-release-%C",
            "-o",
            "BatchMode=yes",
            "-o",
            "ConnectTimeout=8",
            "-o",
            "ServerAliveInterval=10",
            "-o",
            "ServerAliveCountMax=3",
            self.host,
            "cd /opt/xingzhi/rollout && exec flock -n -E 200 /opt/xingzhi/.codex-gateway.lock python3 -uB node.py",
        ]

    @contextlib.contextmanager
    def locked(self):
        # Keep the production rollout lock on the actual SSH channel issuing
        # changes. A disconnected channel cannot continue with an expired lock.
        cmd = self.command()
        with subprocess.Popen(
            cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True
        ) as proc:
            self.proc = proc
            try:
                require(self.reply(handshake=True) == {"locked": True}, "release lock unavailable")
                yield
            finally:
                proc.stdin.close()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.terminate()

    def reply(self, *, handshake=False):
        with selectors.DefaultSelector() as sel:
            sel.register(self.proc.stdout, selectors.EVENT_READ)
            require(sel.select(90), "node response timeout")
        line = self.proc.stdout.readline()
        # Only flock's dedicated conflict status before the first reply is benign.
        if not line and handshake and self.proc.wait(timeout=5) == 200:
            raise LockBusy(self.host)
        require(line, "lost release lock on " + self.host)
        return json.loads(line)

    def call(self, op, **args):
        self.proc.stdin.write(json.dumps(dict(op=op, **args)) + "\n")
        self.proc.stdin.flush()
        result = self.reply()
        if result.get("throttled"):
            raise Throttled(f"{self.host} health probes throttled")
        if op == "standby" and "result" not in result:
            detail = result.get("diagnostic", "unconfirmed")
            print(f"{self.host} standby verification failed: {detail}", file=sys.stderr)
            raise StandbyFailed(self.host)
        if result.get("unhealthy"):
            raise Unhealthy(self.host)
        require("result" in result, f"{self.host} {op} unconfirmed")
        return result["result"]

    def control(self, action="status", **params):
        return self.call("control", action=action, params=params)

    def publish(self, item):
        self.call("publish", target=item)

    def warm(self, item):
        self.call("warm", target=item)

    def check(self, item):
        self.call("check", target=item)

    def probe(self, tag):
        return self.call("probe", tag=tag)

    def retire(self, item):
        return self.call("retire", target=item)


def git(*args):
    return subprocess.check_output(["git", *args], text=True, timeout=45).strip()


def ancestor(base, tip):
    return (
        subprocess.run(
            ["git", "merge-base", "--is-ancestor", base, tip], timeout=15, check=False
        ).returncode
        == 0
    )


class Fleet:
    def __init__(self, root, server=False):
        self.root = root
        self.nodes = [Remote("vps-1", server), Remote("vps", server)]

    @contextlib.contextmanager
    def locks(self):
        with contextlib.ExitStack() as stack:
            for node in self.nodes:
                stack.enter_context(node.locked())
            yield

    def guard(self, item, latest=False):
        validate(item)
        # Approval binds checksums, assets, host ports and compatible live revisions.
        receipt = self.root / "approved" / item["sha"]
        require(json.loads(receipt.read_text()) == item, "approval missing or changed")
        git("fetch", "origin", "main")
        tip = git("rev-parse", "origin/main")
        require(
            git("ls-remote", "origin", "refs/heads/main").split()[0] == tip,
            "remote advanced",
        )
        require(
            ancestor(item["sha"], tip) and (not latest or tip == item["sha"]),
            "revision no longer eligible",
        )

    def snapshot(self, sha):
        command = ["systemctl", "start", f"xingzhi-pre-migration@{sha}.service"]
        if not self.nodes[0].server:
            command = ["ssh", "-o", "BatchMode=yes", "vps-1", *command]
        subprocess.run(command, check=True)

    def available(self, item):
        policy = json.loads((self.root / "capacity.json").read_text())
        return capacity(
            [
                node.call("sample", target=target(item, i))
                for i, node in enumerate(self.nodes)
            ],
            policy,
        )

    def alert(self, event, state):
        info = {
            "event": event,
            "live": state["live"]["sha"],
            "frozen": state["frozen"],
            "running": (state["running"] or {}).get("sha"),
            "pending": (state["pending"] or {}).get("sha"),
        }
        for node in self.nodes:
            try:
                info[node.host] = node.control()
            except (RuntimeError, OSError, ValueError, subprocess.SubprocessError):
                info[node.host] = "unknown"
        print(json.dumps(info), file=sys.stderr, flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--server", action="store_true")
    parser.add_argument("directory", type=Path)
    parser.add_argument(
        "command",
        choices=["initialize", "enqueue", "tick", "watch", "status", "resume"],
    )
    parser.add_argument("manifest", type=Path, nargs="?")
    args = parser.parse_args()
    journal = Journal(args.directory)
    fleet = Fleet(args.directory, args.server)
    runner = Controller(journal, fleet)
    if args.command == "status":
        print(json.dumps(journal.read(), indent=2))
    elif args.command in ("watch", "tick"):
        while True:
            with fleet.locks():
                runner.tick()
                state = journal.read()
                if args.server and (args.directory / "background-enabled").exists() and not state["running"]:
                    from background import reconcile
                    try:
                        reconcile(state["live"])
                    except Exception as exc:
                        print("worker has unconfirmed deliveries" if str(exc) == "worker has unconfirmed deliveries"
                              else "background worker check failed", file=sys.stderr)
                        sys.exit(1)
                    from retention import maintain
                    with journal.lock():
                        maintain(journal, fleet)
            if args.command == "tick" or journal.read()["frozen"]:
                return
            time.sleep(60)
    elif args.command == "resume":
        with fleet.locks(), journal.lock():
            state = journal.read()
            require(
                state["frozen"] and not state["running"],
                "reconcile active release first",
            )
            fleet.guard(state["live"])
            runner.verify(state["live"])
            state["frozen"] = False
            journal.write(state, "operator resumed")
    else:
        if not args.manifest:
            parser.error("manifest required")
        item = json.loads(args.manifest.read_text())
        fleet.guard(item, latest=args.command == "enqueue")
        if args.command == "initialize":
            with fleet.locks():
                runner.verify(item)
                for i, node in enumerate(fleet.nodes):
                    node.publish(target(item, i))
                journal.initialize(item)
        else:
            journal.enqueue(item, ancestor)


if __name__ == "__main__":
    try:
        main()
    except LockBusy as exc:
        print(f"Release lock busy on {exc}", file=sys.stderr)
        sys.exit(46 if str(exc) == "vps-1" else 47)
    except StandbyFailed as exc:
        sys.exit(48 if str(exc) == "vps-1" else 49)
