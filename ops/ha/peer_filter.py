"""Only allow the peer status service over the existing WireGuard mesh."""
import os
from pathlib import Path
import subprocess
import sys

from peer_status import MESH


def rules(node):
    owner = "xzpgaux" if node == "vps-1" else "starlacepg"
    for name, peer in MESH.items():
        if name == node:
            continue
        pin = ["-p", "tcp", "--dport", "18008", "-m", "comment", "--comment", "xz-patroni-status"]
        yield "XZDM_IN", ["-i", "wg-xzha", "-s", peer, "-d", MESH[node], *pin, "-j", "ACCEPT"]
        yield "XZDM_OUT", ["-o", "wg-xzha", "-s", MESH[node], "-d", peer, *pin,
                           "-m", "owner", "--uid-owner", owner, "-j", "ACCEPT"]


def apply(node, enable):
    for chain, rule in rules(node):
        cmd = ["/usr/sbin/iptables", "-w", "5"]
        subprocess.run(cmd + ["-S", chain], stdout=subprocess.DEVNULL, check=True)
        present = subprocess.run(cmd + ["-C", chain, *rule], stderr=subprocess.DEVNULL).returncode
        if present not in (0, 1):
            raise RuntimeError("cannot verify filter")
        if enable and present == 1:
            subprocess.run(cmd + ["-I", chain, "1", *rule], check=True)
            subprocess.run(cmd + ["-C", chain, *rule], check=True)
        if not enable and present == 0:
            subprocess.run(cmd + ["-D", chain, *rule], check=True)


if __name__ == "__main__":
    if os.geteuid() or sys.argv[1:] not in (["start"], ["stop"]):
        sys.exit("expected root and start or stop")
    host = Path("/var/lib/xingzhi-release/trio/host").read_text().strip()
    apply(host, sys.argv[1] == "start")
