"""Bounded cold-boot checks. Never delete a route, open the watchdog or create a container."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import time


def wait_mesh():
    # A transient priority conflict during boot previously cancelled the entire
    # dependency tree. The original mesh unit still checks for collisions.
    for _ in range(45):
        result = subprocess.check_output(["/usr/sbin/ip", "-4", "-j", "rule", "show"], timeout=2)
        if not any(rule.get("priority") == 10444 for rule in json.loads(result)):
            return
        time.sleep(1)
    raise RuntimeError("mesh routing priority is still occupied")


def edge():
    name = "starlace-edge-proxy-1"
    path = Path("/opt/starlace-edge/Caddyfile")
    if (path.resolve() != path or path.stat().st_uid != 0 or path.stat().st_mode & 0o022
            or hashlib.sha256(path.read_bytes()).hexdigest() !=
            "2951f04e452e4343c35afc85d1f72a2e5c2abf410533ff27cd5ba6c74fa3512e"):
        raise RuntimeError("secondary ingress configuration changed")
    container, = json.loads(subprocess.check_output(
        ["/usr/bin/docker", "inspect", "--type=container", name], timeout=8))
    if (container["Id"] != "2b3cbe24aa011f1f6dc8028af755ee3852ba17da1203ef20b96af1a835dc2c31"
            or container["Image"] != "sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0"
            or container["HostConfig"]["RestartPolicy"]["Name"] != "unless-stopped"):
        raise RuntimeError("secondary ingress identity changed")
    if not container["State"]["Running"]:
        if container["State"]["Status"] != "exited":
            raise RuntimeError("unexpected ingress state")
        subprocess.run(["/usr/bin/docker", "start", container["Id"]], check=True, timeout=30)


if __name__ == "__main__":
    {"edge": edge, "mesh": wait_mesh}[sys.argv[1]]()
