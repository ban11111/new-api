"""Administrator workstation. One SSH connection per host for the entire operation."""
from contextlib import ExitStack
from dataclasses import asdict
from pathlib import Path
import json
import hashlib
import re
import subprocess
import sys
import time

sys.path[:0] = [str(Path(__file__).resolve().parent), str(Path(__file__).resolve().parents[1] / "rollout")]
from pair_operator import line, send
from cutover_checkpoint import PROGRAMS
from cutover_quorum import workstation
from trio_traffic import OLD, SG, AUX, Traffic, require, maintenance_isolated



class Node:
    def __init__(self, stack, host, live, session="", tip=""):
        self.process = stack.enter_context(subprocess.Popen(
            ["ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10",
             "-o", "ServerAliveCountMax=3", host, "sudo", "-n", "python3", "-IB",
             "/opt/xz-ha/cutover_node.py", host, live, *([session] if session else []), *([tip] if tip else [])],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0))
        stack.callback(self.process.stdin.close)
        self.ready = line(self.process)
        require(self.ready["node"] == host, "wrong host")
        for name, digest in self.ready["programs"].items():
            require(name in PROGRAMS and digest == hashlib.sha256(Path(__file__).with_name(name).read_bytes()).hexdigest(),
                    "different operations script")
        require(set(self.ready["programs"]) == set(PROGRAMS), "missing operations script")

    def call(self, op, **params):
        send(self.process, dict(op=op, **params))
        result = line(self.process)
        if isinstance(result, dict) and "failure" in result:
            print(self.ready["node"], op, result, file=sys.stderr, flush=True)
        return result

    def control(self, action="status", **params):
        return self.call("control", action=action, params=params)

    def probe(self, tag, count):
        return self.call("probe", tag=tag, count=count)


def validate(reports):
    require(set(reports) == {OLD, SG, AUX}, "missing member")
    reference = reports[OLD]["database"]
    for host, report in reports.items():
        pg = report["database"]
        require(report["node"] == host and pg["standby"] is (host != OLD)
                and pg["system"] == reference["system"] and pg["timeline"] == reference["timeline"]
                and report["version"] == reports[OLD]["version"], "different cluster or role")


def candidates(reports):
    validate(reports)
    require(re.fullmatch("[0-9a-f]{64}", reports[OLD]["pair"] or "")
            and reports[SG]["pair"] == reports[OLD]["pair"] and reports[AUX]["pair"] is None,
            "inconsistent Worker pair")


def step(nodes, op):
    for host, node in nodes.items():
        print(host, op, flush=True)
        result = node.call(op)
        require(result is True, f"{host} refused {op}: {result}")


def restore_web(nodes, marked, versions):
    step(nodes, "unchanged")
    step(marked, "resume")
    step(marked, "restore")
    Traffic(nodes).wait(versions)
    step(marked, "clear")


def withdraw(nodes, timeout=90):
    candidates({host: node.ready for host, node in nodes.items()})
    versions = {host: node.ready["version"] for host, node in nodes.items()}
    ports = {host: node.ready["port"] for host, node in nodes.items()}
    Traffic(nodes).wait(versions)
    marked = {}
    try:
        for host, node in nodes.items():
            step({host: node}, "pin")
            marked[host] = node
        step(nodes, "withdraw")
        deadline = time.monotonic() + timeout
        while not maintenance_isolated(nodes, ports):
            require(time.monotonic() < deadline, "withdrawal timed out")
            time.sleep(1)
        step(nodes, "pause")
        while True:
            results = [node.call("drained") for node in nodes.values()]
            require(all(type(v) is bool for v in results), "ambiguous drain")
            require(time.monotonic() < deadline, "natural drain timed out")
            if all(results):
                break
            time.sleep(1)
        step(nodes, "unchanged")
        require(maintenance_isolated(nodes, ports), "withdrawal lost")
        step(nodes, "drained")
    except BaseException:
        restore_web(nodes, marked, versions)
        raise


def reverse_test(nodes):
    """Leave both restart grants revoked and Contabo sealed on success."""
    versions = {host: node.ready["version"] for host, node in nodes.items()}
    step(nodes, "drained")
    step({host: nodes[host] for host in (SG, AUX, OLD)}, "stop_jobs")
    step({OLD: nodes[OLD]}, "quiet")
    step(nodes, "disconnect")
    revoked = {}
    sealed = True
    try:
        lsn = nodes[OLD].call("watermark")
        require(isinstance(lsn, str) and re.fullmatch("[0-9A-F]{1,8}/[0-9A-F]{1,8}", lsn), "bad watermark")
        for host in (OLD, SG):
            step({host: nodes[host]}, "revoke")
            revoked[host] = nodes[host]
        sealed = False
        try:
            require(nodes[SG].call("open", lsn=lsn) is True, "replication access denied")
            for host in (OLD, AUX):
                require(nodes[host].call("prove", lsn=lsn) is True, "reverse replication failed on " + host)
        finally:
            step({SG: nodes[SG]}, "seal")
            sealed = True
        step(nodes, "rollback_check")
        return lsn
    except Exception:
        require(sealed, "unconfirmed standby closure, keep writes blocked")
        step(nodes, "rollback_check")
        step(dict(reversed(revoked.items())), "restore_grant")
        step(nodes, "reconnect")
        step(nodes, "restart_jobs")
        restore_web(nodes, nodes, versions)
        raise


def poll(nodes, op, timeout=60):
    waiting = dict(nodes)
    deadline = time.monotonic() + timeout
    while waiting:
        for name, node in list(waiting.items()):
            result = node.call(op)
            require(type(result) is bool, f"{name} failed {op}: {result}")
            if result:
                del waiting[name]
        if waiting:
            require(time.monotonic() < deadline, "timed out: " + op)
            time.sleep(1)


def enroll(nodes):
    pair = [nodes[n].process for n in (OLD, SG)]
    for proc in pair:
        send(proc, dict(op="enroll"))
    receipt = line(pair[0])["ready"]
    require(receipt == line(pair[1])["ready"] and
            hashlib.sha256(json.dumps(receipt, sort_keys=True).encode()).hexdigest() == nodes[OLD].ready["pair"],
            "candidate binding changed")
    for proc in pair:
        send(proc, dict(commit=receipt))
    for proc in pair:
        require(line(proc) == {"enrolled": True} and line(proc) is True, "incomplete enrollment")
    step({AUX: nodes[AUX]}, "enroll")


def quorum_ready(quorum, paused, timeout=45):
    deadline = time.monotonic() + timeout
    while True:
        try:
            return quorum.original(paused, synchronous=not paused)
        except (KeyError, RuntimeError):
            if time.monotonic() >= deadline:
                raise
        time.sleep(1)


def adopt(nodes, quorum, lsn):
    for name, node in nodes.items():
        require(node.call("save_pg", lsn=lsn) is True, "missing pre-adoption backup on " + name)
    quorum.initialize()
    print("All backups verified, maintenance and pause active", flush=True)
    step(dict(reversed(nodes.items())), "stop_pg")
    step(nodes, "prepare_pg")
    step(nodes, "start_pg")
    poll(nodes, "stream")
    print("Single-use startup, original timeline and both streams verified", flush=True)
    step(nodes, "adopt")
    step(nodes, "peers")
    quorum_ready(quorum, True)
    lease = quorum.activate()
    require(quorum_ready(quorum, False)["leader"][2] == lease, "leadership changed")
    poll(nodes, "ready")
    print("Primary lease, watchdog, synchronous candidate and physical slots verified", flush=True)
    enroll(nodes)
    step(nodes, "arm")
    poll(nodes, "route")
    step(dict(reversed(nodes.items())), "launch")
    poll(nodes, "healthy")
    step(nodes, "boot")
    require(quorum.original(False, synchronous=True)["leader"][2] == lease, "leadership changed")
    print("Controlled workers and cold-start units verified", flush=True)
    step(nodes, "open_jobs")
    step(nodes, "resume")
    step(nodes, "restore")
    Traffic(nodes).wait({host: node.ready["version"] for host, node in nodes.items()})
    step(nodes, "clear")
    return lease


def commission(live, session, tip, ctl):
    require(re.fullmatch("[a-f0-9]{64}", live) and re.fullmatch("[a-f0-9]{32}", session)
            and re.fullmatch("[a-f0-9]{40}", tip), "invalid maintenance arguments")
    with ExitStack() as stack:
        nodes = {host: Node(stack, host, live, session, tip) for host in (OLD, SG, AUX)}
        candidates({host: node.ready for host, node in nodes.items()})
        quorum = stack.enter_context(workstation(ctl, nodes[OLD].ready["database"]["system"], session))
        inventory = {host: asdict(member) for host, member in quorum.election.members.items()}
        digest = hashlib.sha256(json.dumps(inventory, sort_keys=True).encode()).hexdigest()
        require(all(node.ready["inventory"] == digest for node in nodes.values()) and not quorum.read(),
                "inventory or namespace changed")
        withdraw(nodes)
        print("Both ingresses withdrawn and all application requests drained", flush=True)
        lsn = reverse_test(nodes)
        print("Both reverse WAL streams verified, candidate sealed", flush=True)
        lease = adopt(nodes, quorum, lsn)
        for host, node in reversed(nodes.items()):
            require(node.call("finish") is True and node.process.wait(timeout=10) == 0,
                    "incomplete verification on " + host)
        require(quorum.original(False, synchronous=True)["leader"][2] == lease, "leadership changed")
        return lease


def inspect(live, session=""):
    require(not session or re.fullmatch("[a-f0-9]{32}", session), "invalid session")
    require(re.fullmatch("[a-f0-9]{64}", live), "invalid release")
    with ExitStack() as stack:
        nodes = {host: Node(stack, host, live, session) for host in (OLD, SG, AUX)}
        (candidates if session else validate)({host: node.ready for host, node in nodes.items()})
        Traffic(nodes).wait({host: node.ready["version"] for host, node in nodes.items()})
        for host, node in reversed(nodes.items()):
            require(node.call("finish") is True and node.process.wait(timeout=10) == 0, "unconfirmed session")
            print(host, node.ready["version"], "standby" if node.ready["database"]["standby"] else "writer",
                  "unchanged", flush=True)


if __name__ == "__main__":
    inspect(*sys.argv[1:])
