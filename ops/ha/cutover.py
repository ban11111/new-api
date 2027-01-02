"""Administrator workstation. One SSH connection per host for the entire operation."""
from contextlib import ExitStack
from pathlib import Path
import hashlib
import re
import subprocess
import sys
import time

sys.path[:0] = [str(Path(__file__).resolve().parent), str(Path(__file__).resolve().parents[1] / "rollout")]
from pair_operator import line, send
from trio_traffic import OLD, SG, AUX, Traffic, require, maintenance_isolated


PROGRAMS = {"cutover_node.py", "cutover_checkpoint.py", "cutover_jobs.py", "cutover_reverse.py", "reverse_stream.py"}


class Node:
    def __init__(self, stack, host, live, session="", tip=""):
        self.process = stack.enter_context(subprocess.Popen(
            ["ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10",
             "-o", "ServerAliveCountMax=3", host, "sudo", "-n", "python3", "-IB",
             "/opt/xz-ha/cutover_node.py", host, live, *([session] if session else []), *([tip] if tip else [])], stdin=subprocess.PIPE, stdout=subprocess.PIPE))
        stack.callback(self.process.stdin.close)
        self.ready = line(self.process)
        require(self.ready["node"] == host, "wrong host")
        for name, digest in self.ready["programs"].items():
            require(name in PROGRAMS and digest == hashlib.sha256(Path(__file__).with_name(name).read_bytes()).hexdigest(),
                    "different operations script")
        require(set(self.ready["programs"]) == PROGRAMS, "missing operations script")

    def call(self, op, **params):
        send(self.process, dict(op=op, **params))
        return line(self.process)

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
