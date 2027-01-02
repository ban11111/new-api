"""Administrator workstation. One SSH connection per host for the entire operation."""
from contextlib import ExitStack
from pathlib import Path
import re
import subprocess
import sys

sys.path[:0] = [str(Path(__file__).resolve().parent), str(Path(__file__).resolve().parents[1] / "rollout")]
from pair_operator import line, send
from trio_traffic import OLD, SG, AUX, Traffic, require


class Node:
    def __init__(self, stack, host, live):
        self.process = stack.enter_context(subprocess.Popen(
            ["ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10",
             "-o", "ServerAliveCountMax=3", host, "sudo", "-n", "python3", "-IB",
             "/opt/xz-ha/cutover_node.py", host, live], stdin=subprocess.PIPE, stdout=subprocess.PIPE))
        stack.callback(self.process.stdin.close)
        self.ready = line(self.process)
        require(self.ready["node"] == host, "wrong host")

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


def inspect(live):
    require(re.fullmatch("[a-f0-9]{64}", live), "invalid release")
    with ExitStack() as stack:
        nodes = {host: Node(stack, host, live) for host in (OLD, SG, AUX)}
        validate({host: node.ready for host, node in nodes.items()})
        Traffic(nodes).wait({host: node.ready["version"] for host, node in nodes.items()})
        for host, node in reversed(nodes.items()):
            require(node.call("finish") is True and node.process.wait(timeout=10) == 0, "unconfirmed session")
            print(host, node.ready["version"], "standby" if node.ready["database"]["standby"] else "writer",
                  "unchanged", flush=True)


if __name__ == "__main__":
    inspect(*sys.argv[1:])
