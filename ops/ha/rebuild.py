"""Rebuild a cold member in a new directory. Never rewrite the previous timeline."""
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

from pre_promote import authorize


def system_id(bin_dir, data):
    raw = subprocess.check_output([str(Path(bin_dir) / "pg_controldata"), str(data)],
                                  env={"LC_ALL": "C", "LD_LIBRARY_PATH": os.getenv("LD_LIBRARY_PATH", "")},
                                  text=True, timeout=5)
    return re.search(r"^Database system identifier:\s+(\d+)$", raw, re.M)[1]


def rebuild(cfg, spec, system, source):
    pg = cfg["postgresql"]
    tools = Path(pg["bin_dir"])
    original = Path(pg["data_dir"])
    root = Path(spec["root"])
    host, port = spec["peers"][source["leader"]]
    lab = (cfg["scope"].startswith("xzlab") and Path("/.dockerenv").exists()
           and Path("/run/lab-scope").read_text() == cfg["scope"] and root == Path("/labdata/rejoin"))
    if (not root.is_dir() or root.resolve() != root or root.stat().st_uid != os.geteuid()
            or root.stat().st_mode & 0o077 or original in root.parents or original == root
            or not original.is_dir() or any((original / "pg_tblspc").iterdir())
            or (original / "pg_wal").is_symlink()):
        raise RuntimeError("unsupported database layout")
    if not lab and (port != 15432 or host not in ("10.79.44.1", "10.79.44.2")):
        raise RuntimeError("unapproved replication endpoint")
    env = dict(LC_ALL="C", LD_LIBRARY_PATH=os.getenv("LD_LIBRARY_PATH", ""),
               PGCONNECT_TIMEOUT="5", PGSSLMODE="disable" if lab else "verify-full")
    if not lab:
        env["PGPASSFILE"] = spec["passfile"]
        env["PGSSLROOTCERT"] = spec["ca"]
    name = "replica-" + str(int(source["revision"]))
    dest = root / name
    if os.path.lexists(dest):
        if (dest.resolve() != dest or dest.stat().st_uid != os.geteuid() or dest.stat().st_mode & 0o077
                or not (dest / "standby.signal").is_file() or system_id(tools, dest) != system):
            raise RuntimeError("existing replica not proven")
    else:
        size = sum(p.stat().st_size for p in original.rglob("*") if p.is_file())
        if shutil.disk_usage(root).free < 2 * size + 1024**3:
            raise RuntimeError("insufficient space for preserved copy")
        if list(root.glob(name + "-pending-*")):
            raise RuntimeError("interrupted copy requires inspection")
        fresh = Path(tempfile.mkdtemp(dir=root, prefix=name + "-pending-"))
        args = [tools / "pg_basebackup", "-D", fresh, "-w", "-R", "-X", "stream",
                "-U", pg["authentication"]["replication"]["username"], "-h", host, "-p", str(port)]
        if lab:
            args.extend(["-c", "fast"])
        subprocess.run(args, check=True, timeout=1200, env=env, capture_output=True)
        subprocess.run([tools / "pg_verifybackup", fresh], check=True, timeout=600,
                       env=env, capture_output=True)
        if (not (fresh / "standby.signal").is_file() or system_id(tools, fresh) != system
                or any((fresh / "pg_tblspc").iterdir())):
            raise RuntimeError("unverified replica")
        if authorize(cfg["scope"], cfg["name"], "source", system) != source:
            raise RuntimeError("writer changed while copying")
        fresh.rename(dest)
    if authorize(cfg["scope"], cfg["name"], "source", system) != source:
        raise RuntimeError("replica grant changed")
    pg["data_dir"] = str(dest)
    print("replica verified; original retained", flush=True)
