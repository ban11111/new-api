"""Cold starts never bootstrap, promote or reuse a previous candidate config."""

import json
import os
import sys
import tempfile
import stat
import time
from pathlib import Path

from adoption import live_identity, TICKET
from pre_promote import authorize
from rebuild import system_id, rebuild


def replica_config(cfg):
    cfg.pop("bootstrap", None)
    cfg["tags"] = {"nofailover": True}
    pg = cfg["postgresql"]
    pg["remove_data_directory_on_rewind_failure"] = False
    pg["remove_data_directory_on_diverged_timelines"] = False
    pg["pre_promote"] = "/bin/false"
    return cfg


def replication_runtime(pg, source):
    # Patroni may write a passfile reference even with an external PGPASSFILE.
    # Keep any future Patroni writes separate from the provisioned credentials.
    dest = Path(pg["pgpass"])
    info = source.lstat()
    directory = dest.parent.stat()
    if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid() or info.st_mode & 0o077
            or not info.st_size or source.resolve() != source or dest.parent.resolve() != dest.parent
            or directory.st_uid != os.geteuid() or directory.st_mode & 0o077 or source == dest):
        raise PermissionError("unprotected replication files")
    with tempfile.NamedTemporaryFile(dir=dest.parent, delete=False) as f:
        f.write(source.read_bytes())
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, dest)
    pg["use_unix_socket_repl"] = True
    # The divergence check opens a SQL connection before IDENTIFY_SYSTEM.
    # Never fall back to remote postgres. Diverged nodes use cold rebuild.
    auth = pg["authentication"]
    auth["rewind"] = dict(auth["replication"])


def start(source, runtime):
    if any(key.startswith("PATRONI_") for key in os.environ):
        sys.exit("refusing inherited Patroni overrides")
    cfg = json.loads(source.read_text())
    if len(sys.argv) == 4:
        credentials = Path(os.environ["CREDENTIALS_DIRECTORY"])
        password = (credentials / "dcs_password").read_text().strip()
        if not password or "etcd" in cfg:
            sys.exit("invalid DCS configuration")
        cfg["etcd3"] = dict(hosts=["127.0.0.1:2379"], protocol="https", use_proxies=True,
                            cacert=str(credentials / "etcd-ca.pem"), cert=str(credentials / "broker.pem"),
                            key=str(credentials / "broker.key"), username="xz-patroni-" + cfg["name"],
                            password=password)
    pg = cfg["postgresql"]
    data = Path(pg["data_dir"])
    if (data / "PG_VERSION").read_text().strip() != "16":
        sys.exit("unexpected data directory")
    system = system_id(pg["bin_dir"], data)
    spec = cfg.pop("rejoin")
    if len(sys.argv) == 4:
        replication_runtime(pg, Path(spec["passfile"]))
    adopting = os.path.lexists(TICKET)
    if adopting:
        # Prefer a promotable peer to the auxiliary voter. A cold rejoin
        # always goes through replica_config and never inherits priority.
        if not cfg["tags"].get("nofailover"):
            cfg["tags"]["sync_priority"] = 2
        binary = Path(pg["bin_dir"]) / "postgres"
        identity = live_identity(data, binary)
        if not authorize(cfg["scope"], cfg["name"], "adopt", system, target=identity):
            sys.exit("live adoption denied")
        if not pg.get("pre_promote") or "initdb" in cfg.get("bootstrap", {}):
            sys.exit("invalid live adoption policy")
    else:
        cfg = replica_config(cfg)
        while True:
            try:
                leader = authorize(cfg["scope"], cfg["name"], "source", system)
                if leader:
                    break
            except (OSError, ValueError):
                pass
            print("boot held: no verified remote writer", flush=True)
            time.sleep(2)
        rebuild(cfg, spec, system, leader)
    os.umask(0o077)
    tmp = runtime.with_suffix(".new")
    tmp.unlink(missing_ok=True)
    with tmp.open("x") as out:
        json.dump(cfg, out)
    tmp.replace(runtime)
    if adopting and live_identity(data, binary) != identity:
        sys.exit("postmaster changed during adoption")
    print("live adoption" if adopting else "boot admitted: replica only", flush=True)
    os.execv(sys.argv[3] if len(sys.argv) == 4 else "/usr/bin/patroni", ["patroni", str(runtime)])


if __name__ == "__main__":
    start(Path(sys.argv[1]), Path(sys.argv[2]))
