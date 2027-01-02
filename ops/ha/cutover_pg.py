"""Single-use database adoption. No power or promotion authority."""
from contextlib import closing
import hashlib
import http.client
import json
import os
from pathlib import Path
import pwd
import subprocess
import time

from controller import require
from trio_manifest import AUX, MAIN, MESH
import adoption
import candidate_hba
import initial_start
import legacy_guard
import legacy_units
import unit_profiles
from cutover_reverse import GRANT, OLD, SG, install
from reverse_stream import position

TARGET = Path("/etc/xz-data-app/pg.env")
ROUTE = Path("/etc/xz-ha/route.json")
PENDING = ROUTE.with_name("route.pending")
PROFILE = Path("/etc/xz-ha-replication/patroni.json")
MANAGED = Path("/var/lib/xz-patroni/managed/postgresql.conf")
LOCAL = b"TARGET=127.0.0.1:25435\n"


def ticket(path, values):
    require(path.parent.resolve() == path.parent and path.parent.stat().st_uid == 0
            and not path.parent.stat().st_mode & 0o022, "insecure runtime directory")
    with path.open("x") as out:
        os.fchmod(out.fileno(), 0o600)
        json.dump(dict(values, issued=time.monotonic()), out)


def systemctl(*args, timeout=30):
    return subprocess.check_output(["systemctl", *args], timeout=timeout, text=True,
                                   stderr=subprocess.DEVNULL).strip()


def active(unit):
    return systemctl("show", "--value", "-p", "ActiveState", unit) == "active"


def settings(name, pg):
    params = dict(pg["parameters"], listen_addresses=pg["listen"].rsplit(":", 1)[0],
                  port=15433 if name == AUX else 15432, cluster_name="xz", max_connections=100,
                  max_locks_per_transaction=64, max_prepared_transactions=0, max_worker_processes=8,
                  max_wal_senders=10, max_replication_slots=10, wal_level="replica",
                  wal_log_hints="on", hot_standby="on", full_page_writes="on", fsync="on",
                  synchronous_commit="remote_apply", synchronous_standby_names="FIRST 1 (\"vps-contabo\",\"vps-1\")")
    if name != OLD:
        params.update(primary_conninfo="host=10.79.44.1 port=15432 user=starlace_stream "
                      "sslmode=verify-full sslrootcert=/etc/xz-ha-replication/roots.pem "
                      "passfile=/etc/xz-ha-replication/pgpass application_name=" + name,
                      recovery_target_timeline="latest")
    return ("include='/etc/xz-ha-replication/base.conf'\n" +
            "".join(f"{k} = '{v}'\n" for k, v in params.items())).encode()


class Postgres:
    def __init__(self, name, session, original, before):
        self.name, self.session, self.original = name, session, original
        self.units = {k: v for k, v in before.items() if k != GRANT.name}
        self.store = Path("/etc/xz-ha-before-" + session)
        self.backup = Path("/etc/xz-original-" + session)
        self.cfg = unit_profiles.database(name)
        require(json.loads(PROFILE.read_bytes()) == self.cfg, "wrong Patroni profile")
        _, self.owner, unit, _ = unit_profiles.NODES[name]
        self.legacy = unit + ".service"
        self.user = pwd.getpwnam(self.owner)
        self.pg = self.cfg["postgresql"]
        self.data = Path(self.pg["data_dir"])
        self.binary = Path(self.pg["bin_dir"]) / "postgres"
        self.lib = str(self.binary.parents[3] / "x86_64-linux-gnu")
        self.socket = Path(self.pg["parameters"]["unix_socket_directories"])
        self.hba = Path(self.pg["parameters"]["hba_file"])
        self.external = self.hba.with_name("postgresql.conf")
        self.env = dict(LC_ALL="C", LD_LIBRARY_PATH=self.lib, PATH=self.pg["bin_dir"] + ":/usr/bin:/bin",
                        PGCONNECT_TIMEOUT="3", PGOPTIONS="-c statement_timeout=4000")
        self.files = [self.external, self.hba, self.hba.with_name("pg_ident.conf"), TARGET, PENDING,
                      PROFILE, Path(self.pg["custom_conf"]), self.data / "postgresql.auto.conf"]
        self.saved = {p: p.read_bytes() for p in self.files}
        require(all(p.resolve() == p and p.is_file() and p.stat().st_nlink == 1 and
                    p.stat().st_uid == (self.user.pw_uid if p.parent == self.data else 0)
                    and not p.stat().st_mode & 0o022 for p in self.files), "unsafe database file")
        fixed = "127.0.0.1" if name == OLD else MESH[OLD]
        require(self.saved[TARGET] == f"TARGET={fixed}:15432\n".encode()
                and json.loads(self.saved[PENDING]) == dict(scope="xz", node=name,
                    backends={n: MESH[n] + ":15432" for n in MAIN}), "wrong legacy or pending relay")
        require(all(not s.strip() or s.lstrip().startswith(b"#") for s in
                    self.saved[self.data / "postgresql.auto.conf"].splitlines()), "unmanaged setting")
        require(not any(MANAGED.parent.iterdir()) and not any((self.data / "pg_tblspc").iterdir())
                and not (self.data / "pg_wal").is_symlink()
                and not any(os.path.lexists(p) for p in (self.store, self.backup, ROUTE,
                                                         initial_start.AUTH, adoption.TICKET)), "not pristine")
        self.config = settings(name, self.pg)
        self.preflight()

    def run(self, tool, *args, pass_fds=()):
        result = subprocess.run([self.binary.with_name(tool), *args], user=self.user.pw_uid,
                                group=self.user.pw_gid, extra_groups=[], env=self.env, cwd=self.data,
                                pass_fds=pass_fds, capture_output=True, text=True, timeout=8)
        require(result.returncode == 0, "PostgreSQL operation failed: " + tool)
        return result.stdout.strip()

    def query(self, sql):
        return self.run("psql", "-XAtqw", "-v", "ON_ERROR_STOP=1", "-h", self.socket, "-p",
                        "15433" if self.name == AUX else "15432", "-U", "postgres", "-d", "postgres", "-c", sql)

    def preflight(self):
        fd = os.memfd_create("candidate-postgresql")
        try:
            os.write(fd, self.config)
            os.fchown(fd, self.user.pw_uid, self.user.pw_gid)
            os.fchmod(fd, 0o400)
            for key, value in [("cluster_name", "xz"), ("synchronous_commit", "remote_apply"),
                               ("hba_file", str(self.hba)), ("wal_log_hints", "on"),
                               ("ssl", "off" if self.name == AUX else "on")]:
                os.lseek(fd, 0, 0)
                require(self.run("postgres", "-D", self.data, "-c", f"config_file=/proc/self/fd/{fd}",
                                 "-C", key, pass_fds=(fd,)) == value, "wrong startup parameter " + key)
        finally:
            os.close(fd)
        require(self.query("SELECT NOT EXISTS(SELECT FROM pg_file_settings WHERE error IS NOT NULL)"
                           " AND NOT EXISTS(SELECT FROM pg_settings WHERE pending_restart)") == "t",
                "legacy settings not fully loaded")
        require(adoption.live_identity(self.data, self.binary)["pid"] == self.original["pid"],
                "legacy process changed")

    def save(self):
        require(all(p.read_bytes() == data for p, data in self.saved.items()), "configuration changed")
        self.backup.mkdir(mode=0o700)
        legacy_units.flush(self.backup.parent)
        manifest = {}
        for path, data in self.saved.items():
            target = self.backup / path.name
            with target.open("xb") as out:
                out.write(data)
                out.flush()
                os.fsync(out.fileno())
            require(target.read_bytes() == data, "backup mismatch")
            manifest[str(path)] = hashlib.sha256(data).hexdigest()
        with (self.backup / "identity.json").open("x") as out:
            json.dump(dict(node=self.name, original=self.original, files=manifest, units=self.units), out)
            out.flush()
            os.fsync(out.fileno())
        legacy_units.flush(self.backup)

    def stop_legacy(self):
        require(not os.path.lexists(GRANT) and all(p.read_bytes() == data == (self.backup / p.name).read_bytes()
                for p, data in self.saved.items()), "grant or legacy settings changed")
        require(adoption.live_identity(self.data, self.binary)["pid"] == self.original["pid"],
                "wrong legacy process")
        require(systemctl("show", self.legacy, "--value", "-p", "TimeoutStopUSec") == "infinity",
                "finite stop timeout")
        systemctl("stop", self.legacy, timeout=75)
        legacy_units.inactive(self.legacy)
        require(not os.path.lexists(self.data / "postmaster.pid"), "postmaster remains")
        fields = dict(line.split(":", 1) for line in self.run("pg_controldata", self.data).splitlines() if ":" in line)
        require(fields["Database system identifier"].strip() == self.original["system"]
                and fields["Latest checkpoint's TimeLineID"].strip() == self.original["timeline"]
                and fields["Database cluster state"].strip() ==
                ("shut down" if self.name == OLD else "shut down in recovery"), "unexpected shutdown state")
        require(legacy_units.retire(self.store) == self.units, "legacy unit mismatch")

    def prepare(self):
        require(not os.path.lexists(GRANT) and not os.path.lexists(ROUTE), "unexpected authorization")
        legacy_units.verify_saved(self.store, [Path("/etc/systemd/system") / n for n in self.units],
                                  GRANT, self.units)
        install(TARGET, self.saved[TARGET], LOCAL)
        require(PENDING.read_bytes() == self.saved[PENDING], "relay profile changed")
        PENDING.rename(ROUTE)
        legacy_units.flush(ROUTE.parent)
        require(not legacy_guard.inspect_host(), "independent startup remains")
        if self.name == SG:
            install(self.hba, self.saved[self.hba], candidate_hba.render(MESH[OLD], MESH[AUX]).encode())
        with MANAGED.open("xb") as out:
            out.write(self.config)
            out.flush()
            os.fchown(out.fileno(), self.user.pw_uid, self.user.pw_gid)
            os.fchmod(out.fileno(), 0o600)
            os.fsync(out.fileno())
        legacy_units.flush(MANAGED.parent)
        install(self.external, self.saved[self.external], f"include='{MANAGED}'\n".encode())
        require(self.run("postgres", "-D", self.data, "-c", "config_file=" + str(self.external),
                         "-C", "cluster_name") == "xz", "managed include not effective")
        if not self.socket.exists():
            self.socket.mkdir(mode=0o700)
            os.chown(self.socket, self.user.pw_uid, self.user.pw_gid)
        require(self.socket.resolve() == self.socket and self.socket.stat().st_uid == self.user.pw_uid
                and not self.socket.stat().st_mode & 0o077 and not any(self.socket.iterdir()), "socket not idle")
        systemctl("start", "xz-fencing.service")
        require(active("xz-fencing") and not active("xz-patroni"), "unexpected manager")

    def start(self):
        require(not legacy_guard.inspect_host() and MANAGED.read_bytes() == self.config, "initial state changed")
        state = initial_start.identity(self.data, self.binary, self.external)
        require(state["standby"] == (self.name != OLD), "wrong initial role")
        ticket(initial_start.AUTH, dict(identity=state, owner=self.owner, lib=self.lib))
        unit = "xz-initial-" + self.session
        subprocess.run(["systemd-run", "--quiet", "--collect", "--service-type=exec", "--unit=" + unit,
                        "-p", "Restart=no", "-p", "KillMode=mixed", "-p", "KillSignal=SIGINT",
                        "-p", "TimeoutStopSec=infinity", "-p", "LimitCORE=0", "-p", "NoNewPrivileges=yes",
                        "/usr/bin/python3", "-IB", "/opt/xz-ha/initial_start.py"], check=True, timeout=15)
        for _ in range(100):
            require(active(unit), "one-time start exited")
            try:
                self.identity = adoption.live_identity(self.data, self.binary)
                break
            except (ValueError, FileNotFoundError, IndexError):
                time.sleep(0.2)
        else:
            raise TimeoutError("initial database not ready")
        require(not os.path.lexists(initial_start.AUTH)
                and str(self.identity["pid"]) == systemctl("show", unit, "--value", "-p", "MainPID"),
                "unconfirmed initial start")
        self.check()

    def check(self):
        require(adoption.live_identity(self.data, self.binary) == self.identity, "postmaster replaced")
        value = self.query("""SELECT system_identifier, timeline_id, pg_is_in_recovery(),
                current_setting('cluster_name'), current_setting('synchronous_commit'),
                NOT EXISTS(SELECT FROM pg_file_settings WHERE error IS NOT NULL),
                NOT EXISTS(SELECT FROM pg_hba_file_rules WHERE error IS NOT NULL),
                NOT EXISTS(SELECT FROM pg_settings WHERE pending_restart)
                FROM pg_control_system(),pg_control_checkpoint()""")
        expected = "f" if self.name == OLD else "t"
        require(value == self.original["system"] + "|2|" + expected + "|xz|remote_apply|t|t|t",
                "unexpected adopted database")

    def stream(self, lsn):
        require(position(lsn) > 8192, "invalid watermark")
        self.check()
        if self.name == OLD:
            return self.query("""SELECT count(*)=2 AND bool_and(state='streaming' AND replay_lsn IS NOT NULL)
                AND bool_or(application_name='vps-contabo' AND client_addr='10.79.44.2' AND sync_state='sync')
                AND bool_or(application_name='vps-1' AND client_addr='10.79.44.3') FROM pg_stat_replication""") == "t"
        return self.query(f"""SELECT EXISTS(SELECT FROM pg_stat_wal_receiver WHERE received_tli=2
            AND sender_host='10.79.44.1' AND sender_port=15432 AND status='streaming')
            AND NOT pg_is_wal_replay_paused() AND pg_last_wal_replay_lsn()>='{lsn}'""") == "t"

    def adopt(self):
        self.check()
        require(not active("xz-patroni") and not legacy_guard.inspect_host(), "manager already present")
        ticket(adoption.TICKET, dict(scope="xz", node=self.name, system=self.original["system"],
                                     binary=str(self.binary), identity=self.identity))
        systemctl("start", "xz-patroni.service", "xz-peer-status.service")
        for _ in range(60):
            if self.status(True):
                require(not os.path.lexists(adoption.TICKET), "unused adoption ticket")
                self.check()
                return
            time.sleep(0.5)
        raise TimeoutError("paused adoption failed")

    def status(self, paused):
        try:
            with closing(http.client.HTTPConnection("127.0.0.1", 8008, timeout=1)) as conn:
                conn.request("GET", "/patroni")
                response = conn.getresponse()
                if response.status != 200:
                    return False
                row = json.loads(response.read(65536))
        except (OSError, http.client.HTTPException):
            return False
        return (row["state"] == "running" and row["patroni"]["name"] == self.name
                and str(row["database_system_identifier"]) == self.original["system"]
                and row["role"] == ("primary" if self.name == OLD else "replica")
                and bool(row.get("pause")) == paused and not row.get("pending_restart")
                and not row.get("watchdog_failed") and not row.get("failsafe_mode_is_active"))

    def ready(self, lsn):
        if not self.status(False) or not self.stream(lsn):
            return False
        if self.name in MAIN:
            sysfs = Path("/sys/class/watchdog/watchdog0")
            if self.name == OLD:
                if ((sysfs / "state").read_text().strip() != "active"
                        or (sysfs / "timeout").read_text().strip() != "30"):
                    return False
                pid = int(systemctl("show", "xz-patroni", "--value", "-p", "MainPID"))
                require(pid > 1 and any(os.path.realpath(p) == "/dev/watchdog0"
                                        for p in Path(f"/proc/{pid}/fd").iterdir()), "watchdog not owned")
            elif (sysfs / "state").read_text().strip() != "inactive":
                return False
        if self.name == OLD:
            return self.query("""SELECT count(*)=2 AND bool_and(active AND slot_type='physical'
              AND slot_name IN ('vps_contabo','vps_1')) FROM pg_replication_slots""") == "t"
        return True

    def peers(self):
        for host, addr in MESH.items():
            if host == self.name:
                continue
            data = json.loads(self.run_http(addr))
            require(data["patroni"]["name"] == host and data["state"] == "running"
                    and data["role"] == ("primary" if host == OLD else "replica")
                    and str(data["database_system_identifier"]) == self.original["system"], "wrong peer")

    def run_http(self, addr):
        result = subprocess.run(["/usr/bin/curl", "-fsS", "--noproxy", "*", "--max-time", "3",
                                 "http://" + addr + ":18008/patroni"], user=self.user.pw_uid,
                                group=self.user.pw_gid, extra_groups=[], env={"LC_ALL": "C"},
                                capture_output=True, timeout=5)
        require(result.returncode == 0, "unreachable Patroni peer")
        return result.stdout
