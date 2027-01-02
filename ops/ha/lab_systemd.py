"""Exercise unit retirement and first start on an isolated, disposable PG16 instance."""
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time

from initial_start import identity
from legacy_units import block, restore_set, snapshot

name = "xzlab" + secrets.token_hex(6)
root = Path("/run", name)
owner = name + "owner"
legacy = Path("/run/systemd/system", name + ".service")
first = name + "first.service"
base, = [Path(s or "/") for s in ("/opt/starlace-standby/runtime", "/opt/xz-pg-live/runtime", "")
         if (Path(s or "/") / "usr/lib/postgresql/16/bin/initdb").is_file()]
bin_dir = base / "usr/lib/postgresql/16/bin"
lib = base / "usr/lib/x86_64-linux-gnu"
data = root / "data"
ticket = root / "initial-once"
pg = bin_dir / "postgres"
control = root / "control"
work = root / "work"


def call(*args, check=True):
    return subprocess.run(args, text=True, capture_output=True, check=check, timeout=30)


def ctl(*args, check=True):
    return call("systemctl", *args, check=check).stdout.strip()


def as_owner(*args):
    return call("runuser", "-u", owner, "--", "env", "LD_LIBRARY_PATH=" + str(lib), *args).stdout.strip()


def sql(statement):
    return as_owner(bin_dir / "psql", "-XAtw", "-v", "ON_ERROR_STOP=1", "-h", work, "-p", "25494",
                    "-d", "postgres", "-c", statement)


def wait_for_db(unit):
    for _ in range(50):
        if (data / "postmaster.pid").exists() and (work / ".s.PGSQL.25494").exists():
            try:
                pid = int(ctl("show", "-p", "MainPID", "--value", unit))
                if int((data / "postmaster.pid").read_text().splitlines()[0]) == pid and pid > 1:
                    assert unit in Path(f"/proc/{pid}/cgroup").read_text()
                    return sql("SELECT system_identifier FROM pg_control_system()")
            except (subprocess.CalledProcessError, FileNotFoundError, IndexError):
                pass
        time.sleep(.2)
    raise RuntimeError("postmaster not owned by expected unit")


if __name__ == "__main__":
    if not __debug__ or os.geteuid() != 0 or root.exists() or legacy.exists():
        sys.exit("invalid test conditions")
    os.umask(0o077)
    root.mkdir(mode=0o711)
    root.chmod(0o711)
    common = """Type=exec
PrivateNetwork=yes
PrivateDevices=yes
NoNewPrivileges=yes
ProtectHome=yes
ProtectSystem=strict
InaccessiblePaths=-/etc/starlace-standby -/etc/xz-pg-aux -/etc/xz-quorum -/etc/credstore.encrypted -/run/docker.sock -/var/lib/starlace-standby -/var/lib/xz-pg-aux
MemoryMax=256M
CPUQuota=40%
RuntimeMaxSec=150
KillMode=mixed
KillSignal=SIGINT
SendSIGKILL=no
TimeoutStopSec=60
LimitCORE=0"""
    try:
        call("systemd-run", "--quiet", "--collect", "--unit", owner, "-p", "Type=exec", "-p", "DynamicUser=yes", "-p",
             "User=" + owner, "-p", "PrivateNetwork=yes", "-p", "RuntimeMaxSec=300", "/bin/sleep", "295")
        for directory in (work, data):
            directory.mkdir(mode=0o700)
            call("chown", owner + ":" + owner, directory)
        control.mkdir(mode=0o700)
        as_owner(bin_dir / "initdb", "-A", "peer", "--auth-host=reject", "--no-sync", "-D", data)
        config = data / "postgresql.conf"
        with config.open("a") as out:
            out.write(f"\nlisten_addresses=''\nunix_socket_directories='{work}'\nport=25494\nshared_buffers='16MB'\nmax_connections=20\n")
        definition = f"""[Service]
{common}
User={owner}
ReadWritePaths={work} {data}
Environment=LD_LIBRARY_PATH={lib}
ExecStart={pg} -D {data}
Restart=on-failure
"""
        with legacy.open("x") as out:
            out.write(definition)
        ctl("daemon-reload")
        ctl("start", legacy.name)
        system = wait_for_db(legacy.name)
        sql("CREATE TABLE canary (value integer); INSERT INTO canary VALUES (7)")
        ctl("stop", legacy.name)
        grant = root / "lab-grant"
        grant.write_text("fixture")
        files = [legacy, grant]
        before = snapshot(files)
        (control / "manifest").write_text(json.dumps(before))
        block(legacy, control)
        block(grant, control, grant=True)
        ctl("daemon-reload")
        assert ctl("show", "--value", "-p", "LoadState", legacy.name) == "masked"
        assert call("systemctl", "start", legacy.name, check=False).returncode != 0
        print("PASS old unit blocked", flush=True)
        script = Path(__file__).resolve().with_name("initial_start.py")
        launch = root / "launch.py"
        launch.write_text(script.read_text().replace('Path("/run/xz-fencing/initial-once")', f'Path("{ticket}")'))
        (root / "legacy_guard.py").write_text(
            f"import os\ndef inspect_host(): return os.path.exists('{root}/old-grant') or os.readlink('{legacy}') != '/dev/null'\n")
        state = identity(data, pg, config)
        with ticket.open("x") as out:
            json.dump(dict(identity=state, owner=owner, lib=str(lib), issued=time.monotonic()), out)
        old_grant = root / "old-grant"
        old_grant.touch()
        refused = call("/usr/bin/python3", "-IB", launch, check=False)
        assert refused.returncode and "independent startup" in refused.stderr
        assert ticket.exists() and not (data / "postmaster.pid").exists()
        old_grant.unlink()
        print("PASS residual grant refused before start", flush=True)
        opts = [x for line in common.splitlines() for x in ("-p", line)]
        call("systemd-run", "--quiet", "--unit", first, *opts, "-p", "Restart=no",
             "-p", "ReadWritePaths=" + str(root), "/usr/bin/python3", "-IB", launch)
        assert wait_for_db(first) == system and not ticket.exists()
        assert sql("SELECT value FROM canary") == "7"
        assert call("/usr/bin/python3", "-IB", launch, check=False).returncode != 0
        print("PASS single use, correct cgroup, identity and data", flush=True)
        ctl("stop", first)
        saved = control / grant.name
        saved.rename(root / "missing")
        for failure in ("missing", "corrupt"):
            if failure == "corrupt":
                (root / "missing").rename(saved)
                saved.write_text("changed")
            try:
                restore_set(control, files, grant, before)
            except RuntimeError:
                assert not grant.exists() and os.readlink(legacy) == "/dev/null"
            else:
                raise AssertionError("invalid rollback accepted")
        print("PASS incomplete or altered rollback refused", flush=True)
        saved.write_text("fixture")
        restore_set(control, files, grant, before)
        assert grant.read_text() == "fixture"
        ctl("start", legacy.name)
        assert wait_for_db(legacy.name) == system
        assert sql("SELECT value FROM canary") == "7"
        print("PASS legacy rollback", flush=True)
    finally:
        for unit in (first, legacy.name):
            ctl("stop", unit, check=False)
        if (data / "postmaster.pid").exists():
            raise RuntimeError("test still active; preserve evidence")
        legacy.unlink(missing_ok=True)
        ctl("daemon-reload")
        ctl("stop", owner, check=False)
        import shutil
        if root.parent == Path("/run") and root.name.startswith("xzlab") and root.resolve() == root:
            shutil.rmtree(root)
