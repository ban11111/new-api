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
                             "Environment=PGPASSFILE=/etc/xz-ha-replication/pgpass",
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


def database(node):
    """No bootstrap, DCS passwords or legacy primary_conninfo in the static profile."""
    from peer_status import MESH

    runtime, _, socket, keys = NODES[node]
    candidate = bool(keys)
    address = MESH[node]
    port = 15432 if candidate else 15433
    external = "/etc/starlace-standby/postgres" if candidate else "/etc/xz-pg-aux"
    replication = "/etc/xz-ha-replication"
    root = "/var/lib/xz-patroni"
    ca = replication + "/roots.pem"
    params = dict(unix_socket_directories="/run/" + socket, hba_file=external + "/pg_hba.conf",
                  ident_file=external + "/pg_ident.conf")
    pg = dict(listen=("127.0.0.1," + address if candidate else "127.0.0.1") + f":{port}",
              connect_address=f"{address}:{port}", use_unix_socket=True,
              data_dir="/var/lib/starlace-standby/postgres" if candidate else "/var/lib/xz-pg-aux/data",
              config_dir=root + "/managed", custom_conf="/etc/xz-ha-replication/base.conf",
              bin_dir=runtime + "/usr/lib/postgresql/16/bin", pgpass="/run/xz-patroni/pgpass",
              parameters=params, remove_data_directory_on_rewind_failure=False,
              remove_data_directory_on_diverged_timelines=False,
              pre_promote=f"/usr/bin/python3 /opt/xz-ha/pre_promote.py xz {node}" if candidate else "/bin/false",
              authentication=dict(superuser=dict(username="postgres"),
                                  replication=dict(username="starlace_stream", sslmode="verify-full", sslrootcert=ca)))
    peers = {name: [MESH[name], 15432] for name, profile in NODES.items() if profile[3] and name != node}
    return dict(name=node, scope="xz", postgresql=pg,
                tags={} if candidate else dict(nofailover=True),
                watchdog=dict(mode="required" if candidate else "off", device="/dev/watchdog0", safety_margin=-1),
                restapi=dict(listen="127.0.0.1:8008", connect_address=address + ":18008"),
                rejoin=dict(root=root + "/rejoin", ca=ca, passfile=replication + "/pgpass", peers=peers))


def base_config(settings, candidate):
    allowed = set("""unix_socket_permissions shared_buffers jit wal_keep_size max_wal_size min_wal_size
        hot_standby_feedback max_standby_streaming_delay restart_after_crash logging_collector
        log_destination log_min_messages log_statement log_line_prefix timezone log_timezone
        ssl ssl_cert_file ssl_key_file ssl_min_protocol_version tcp_keepalives_idle tcp_keepalives_interval
        tcp_keepalives_count tcp_user_timeout wal_sender_timeout wal_receiver_timeout
        wal_receiver_status_interval default_transaction_read_only""".split())
    if not {"unix_socket_permissions", "shared_buffers", "restart_after_crash"} <= settings.keys():
        raise ValueError("incomplete local tuning")
    if candidate:
        if settings.get("ssl") != "on" or not all(settings.get(k) for k in ("ssl_cert_file", "ssl_key_file")):
            raise ValueError("missing replication TLS")
    elif settings.get("default_transaction_read_only") != "on":
        raise ValueError("auxiliary read-only setting required")
    lines = []
    for name in sorted(allowed.intersection(settings)):
        value = settings[name]
        if not value or any(c in value for c in "\r\n\0'\\"):
            raise ValueError("unsupported setting " + name)
        lines.append(f"{name} = '{value}'\n")
    return "".join(lines)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("node", choices=NODES)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    args.output.mkdir(mode=0o700)
    for name, body in render(args.node).items():
        (args.output / name).write_text(body)
