"""Locked production sessions and the operator-independent release guard."""
import contextlib
import json
import selectors
import subprocess
import sys

from controller import require
from release import Remote, LockBusy
from traffic import Unsafe
from trio_stage import CONFIG_CHECK
from trio_manifest import APP, AUX, HOSTS, MAIN, MESH, ROOT, approved, key, target, trusted


class UnconfirmedLock(Unsafe):
    """Handshake did not identify a locked serving node."""


class Peer(Remote):
    timeout = 150

    def __init__(self, name):
        super().__init__(name, server=True)
        self.name = name

    def command(self):
        require(self.name in HOSTS, "unknown peer")
        if self.name == "vps":
            return ["flock", "-n", "-E", "200", "/opt/xingzhi/.codex-gateway.lock",
                    sys.executable, "-IBu", str(APP / "trio_node.py")]
        return [
            "ssh", "-T", "-F", "/dev/null", "-p", "22222", "-b", MESH["vps"],
            "-oBatchMode=yes", "-oIdentitiesOnly=yes", "-oStrictHostKeyChecking=yes",
            "-oGlobalKnownHostsFile=/dev/null", "-oUpdateHostKeys=no", "-oIdentityAgent=none",
            "-oClearAllForwardings=yes", "-oForwardAgent=no", "-oForwardX11=no",
            "-oConnectTimeout=6", "-oServerAliveInterval=8", "-oServerAliveCountMax=3",
            "-oHostKeyAlias=" + self.name, "-oUserKnownHostsFile=" + str(ROOT / "known_hosts"),
            "-i", str(ROOT / ("peer-" + self.name)), "root@" + MESH[self.name], "node-trio",
        ]

    def reply(self, *, handshake=False):
        with selectors.DefaultSelector() as sel:
            sel.register(self.proc.stdout, selectors.EVENT_READ)
            require(sel.select(15 if handshake else self.timeout), "node timed out: " + self.name)
        line = self.proc.stdout.readline(65537)
        if not line and handshake and self.proc.wait(timeout=6) == 200:
            raise LockBusy(self.name)
        require(line.endswith("\n") and len(line) <= 65536, "lost release lock: " + self.name)
        reply = json.loads(line)
        if handshake:
            require(reply == {"name": self.name, "locked": True}, "wrong release peer")
            return {"locked": True}
        if reply.get("fault"):
            raise Unsafe(f"{self.name} {reply['fault']} at {reply.get('at')}")
        return reply

    def artifact(self, op, item):
        record = item.copy()
        require(record.pop("port") == record["ports"][self.name], "wrong node target")
        if op == "check":
            # A legacy peer returns True without checking mounted business files.
            require(self.call(op, id=key(record), config=True) == CONFIG_CHECK,
                    "peer did not verify commerce and inventory configuration")
            return True
        return self.call(op, id=key(record))

    def snapshot(self, item, proof, *, drill=False):
        require(self.name == MAIN[0], "not the backup host")
        original = self.timeout
        self.timeout = 930
        try:
            return self.call("snapshot", id=key(item), proof=proof, drill=drill)
        finally:
            self.timeout = original

    def retention(self, op, item, keep):
        return self.call(op, id=key(item), keep=keep)

    def check(self, item):
        require(self.artifact("check", item) is True, "unverified release")

    def probe(self, tag, count):
        return self.call("probe", tag=tag, count=count)

    def idle(self):
        return self.call("idle")

    def blocked(self):
        return self.call("blocked")

    def fence(self, blocked):
        require(self.call("fence", blocked=blocked) is blocked, "unconfirmed fence")


class Fleet:
    def __init__(self, root=ROOT):
        self.root = root

    @contextlib.contextmanager
    def locks(self, names):
        with contextlib.ExitStack() as stack:
            nodes = {}
            for name in names:
                peer = Peer(name)
                try:
                    stack.enter_context(peer.locked())
                except LockBusy:
                    raise
                except (Unsafe, OSError, ValueError, subprocess.SubprocessError) as error:
                    raise UnconfirmedLock(name) from error
                nodes[name] = peer
            yield nodes

    def git(self, *args):
        repo = trusted(self.root / "main.git", directory=True)
        return subprocess.check_output(
            ["git", "--git-dir=" + str(repo), *args], timeout=75, text=True,
            env={"PATH": "/usr/bin:/bin", "GIT_TERMINAL_PROMPT": "0", "GIT_CONFIG_NOSYSTEM": "1",
                 "GIT_CONFIG_GLOBAL": "/dev/null", "HOME": "/nonexistent"},
        ).strip()

    def ancestor(self, base, tip):
        return self.git("merge-base", base, tip) == base

    def guard(self, release, latest=False):
        require(approved(key(release), self.root) == release, "manifest no longer authorized")
        url = self.git("remote", "get-url", "--all", "origin")
        require(url == "https://github.com/ban11111/new-api.git", "unexpected origin")
        self.git("fetch", "--no-tags", "--no-recurse-submodules", "origin",
                 "refs/heads/main:refs/remotes/origin/main")
        tip = self.git("rev-parse", "refs/remotes/origin/main^{commit}")
        require(self.git("ls-remote", "origin", "refs/heads/main").split() == [tip, "refs/heads/main"],
                "remote main moved")
        require(self.ancestor(release["sha"], tip) and (not latest or release["sha"] == tip),
                "release is not eligible")

    def shortages(self, nodes, item):
        policy = json.loads(trusted(self.root / "capacity.json").read_bytes())
        failures = []
        pools = {"sql": {}, "redis": {}}
        for name in HOSTS:
            if name in nodes:
                sample = nodes[name].artifact("sample", target(item, name))
                for attr in ("cpu_milli", "memory_mb", "disk_mb", "ports"):
                    minimum = policy["nodes"][name][attr]
                    if sample[attr] < minimum:
                        failures.append(dict(host=name, resource=attr, actual=sample[attr], minimum=minimum))
            else:
                require(name == AUX, "primary absent")
                sample = policy["offline_reserve"]
            for pool, counts in pools.items():
                counts[name] = sample[pool]
        for pool, counts in pools.items():
            reserve, maximum = policy["reserve"][pool], policy["budget"][pool]
            actual = sum(counts.values()) + reserve
            if actual > maximum:
                failures.append(dict(host="cluster", resource=pool, actual=actual, maximum=maximum,
                                     nodes=counts, reserve=reserve, offline_aux=AUX not in nodes))
        return failures
