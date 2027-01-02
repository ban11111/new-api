"""Render systemd unit files for offline verification. Does not install or enable them."""
import argparse
from pathlib import Path

NODES = {
    "vps": ("/opt/starlace-standby/runtime", "starlacepg", "starlace-pg-standby",
            ("contabo_client_id", "contabo_client_secret", "contabo_username", "contabo_password")),
    "vps-contabo": ("/opt/xz-pg-live/runtime", "starlacepg", "starlace-pg-standby", ("orange_token",)),
    "vps-1": ("", "xzpgaux", "xz-pg-aux", ()),
}
DCS = {"xz-patroni.service": "patroni", "xz-fencing.service": "broker", "xz-witness.service": "watch"}


def render(node):
    runtime, owner, socket, keys = NODES[node]
    files = [*DCS, "xz-writer.service", "xz-peer-status.service", "xz-peer-filter.service"]
    if keys:
        files.extend(("xz-worker.service", "xz-worker-pg.socket", "xz-worker-pg.service"))
    units = {}
    for filename in files:
        body = Path(__file__).with_name(filename).read_text()
        settings = []
        if filename in DCS:
            secret = f"/etc/credstore.encrypted/xz-quorum/xz-{DCS[filename]}-{node}"
            settings.append("LoadCredentialEncrypted=dcs_password:" + secret)
        if filename == "xz-fencing.service":
            settings.extend(f"LoadCredentialEncrypted={k}:/etc/credstore.encrypted/xz-ha/{k}" for k in keys)
        if filename == "xz-patroni.service":
            body = body.replace("User=postgres", "User=" + owner).replace("Group=postgres", "Group=" + owner)
            settings.extend(["RuntimeDirectory=" + socket, "RuntimeDirectoryPreserve=restart",
                             "Environment=LD_LIBRARY_PATH=" + runtime + "/usr/lib/x86_64-linux-gnu",
                             "Environment=PATH=" + runtime + "/usr/lib/postgresql/16/bin:/usr/bin:/bin"])
            if keys:
                settings += ["SupplementaryGroups=xz-watchdog", "DevicePolicy=closed",
                             "DeviceAllow=/dev/watchdog0 rw",
                             "ExecStartPre=/bin/sh /opt/xz-ha/verify-watchdog.sh"]
        if settings:
            body = body.replace("[Service]\n", "[Service]\n" + "\n".join(settings) + "\n", 1)
        units[filename] = body
    return units


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("node", choices=NODES)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    args.output.mkdir(mode=0o700)
    for name, body in render(args.node).items():
        (args.output / name).write_text(body)
