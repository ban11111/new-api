"""Administrative maintenance session. Hold both deployment and process identities."""
from contextlib import ExitStack
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import traceback

sys.path[:0] = ["/opt/xz-ha", "/opt/xingzhi/rollout-trio"]
import legacy_units
from controller import Journal, require
from trio_manifest import ROOT, HOSTS, MAIN, trusted, approved, target
from trio_node import Agent
import trio_stage as stage
import broker
import cutover_checkpoint as checkpoint
import cutover_pg as pg_handoff
import cutover_join as join
import cutover_jobs as background
import cutover_reverse as reverse
import trio_jobs as jobs
from trio_catalog import persist
from trio_traffic import idle

GRANT = Path("/etc/xz-pg-restart.json")
OLD = "vps"
MARK = ROOT / "maintenance.json"


def lock(stack, name, live, session, tip):
    if name == OLD:
        journal = Journal(ROOT)
        stack.enter_context(journal.lock())
        state = journal.read()
        checkpoint.idle(state, live, bool(tip))
        if tip:
            checkpoint.operations(checkpoint.Fleet(), state["live"], tip)
            checkpoint.confirm(state, live, tip, session)
    fd = stack.enter_context(open("/opt/xingzhi/.codex-gateway.lock", "a"))
    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    if name in MAIN:
        directory = os.open(background.CHECKOUT, os.O_DIRECTORY | os.O_NOFOLLOW)
        stack.callback(os.close, directory)
        fcntl.flock(directory, fcntl.LOCK_EX | fcntl.LOCK_NB)


def originals(name):
    units = Path("/etc/systemd/system")
    files = [units / u for u in legacy_units.LEGACY_UNITS if os.path.lexists(units / u)]
    expected = {"xz-pg-aux.service"}
    if name in MAIN:
        expected = {"starlace-pg-standby.service", GRANT.name}
        if name != OLD:
            expected.update(("xz-pg-restart.socket", "xz-pg-restart@.service"))
    if os.path.lexists(GRANT):
        files.append(GRANT)
    before = legacy_units.snapshot(files)
    require(set(before) == expected, "unexpected legacy startup set")
    return before


def output(*args):
    return subprocess.check_output(args, text=True, timeout=10, stderr=subprocess.DEVNULL).strip()


def database(name):
    broker = json.loads(Path("/etc/xz-ha/broker.json").read_bytes())
    require(broker["node"] == name and broker["allow_power"] is False, "unsafe broker")
    require(not any(os.path.lexists("/etc/xz-ha/" + f) for f in ("route.json", "worker.json")),
            "already enrolled")
    for unit in ("xz-patroni", "xz-fencing", "xz-worker"):
        legacy_units.inactive(unit + ".service")
    aux = name not in MAIN
    unit = "xz-pg-aux" if aux else "starlace-pg-standby"
    socket = "/run/" + unit
    pid = int(output("systemctl", "show", unit, "--value", "-p", "MainPID"))
    require(pid > 1, "database down")
    binary = Path(f"/proc/{pid}/exe").readlink()
    args = Path(f"/proc/{pid}/cmdline").read_bytes().rstrip(b"\0").decode().split("\0")
    require(len(args) == 5 and args[0] == str(binary) and args[1] == "-D" and args[3] == "-c"
            and args[4].startswith("config_file="), "unexpected postmaster")
    data = Path(args[2])
    require(int((data / "postmaster.pid").read_text().splitlines()[0]) == pid
            and (data / "standby.signal").is_file() == (name != OLD), "wrong database role")
    pg = ["runuser", "-u", broker["postgres_user"], "--", "env",
          "LD_LIBRARY_PATH=" + str(binary.parents[3] / "x86_64-linux-gnu")]
    for field, expected in (("data_directory", str(data)), ("port", "15433" if aux else "15432"),
                            ("unix_socket_directories", socket)):
        require(output(*pg, *args, "-C", field) == expected, "legacy configuration drift " + field)
    query = ("select system_identifier,timeline_id,pg_is_in_recovery(),"
             "current_setting('server_version_num'),(select count(*) from pg_replication_slots) "
             "from pg_control_system(),pg_control_checkpoint()")
    fields = output(*pg, str(binary.with_name("psql")), "-XAtqw", "-h", socket, "-p",
                    "15433" if aux else "15432", "-U", "postgres", "-d", "postgres", "-c", query).split("|")
    require(fields == [str(broker["system"]), "2", "f" if name == OLD else "t", "160016", "0"],
            "unexpected legacy cluster")
    return dict(system=fields[0], timeline=fields[1], standby=name != OLD, pid=pid)


def inspect(agent, live):
    name = agent.name
    item = target(approved(live), name)
    agent.handle(dict(op="check", id=live, config=True))
    route = agent.route("status", {})
    require(route["active"] == item["port"] and route["withdrawn"] is False, "wrong live route")
    job = stage.identity(name, item)
    state = job["State"]
    require(state["Running"] and state["Pid"] > 1 and job["HostConfig"]["RestartPolicy"]["Name"]
            == "unless-stopped" and not os.path.lexists(ROOT / "maintenance.json"), "unexpected admission")
    return dict(node=name, container=job["Id"], started=state["StartedAt"], pid=state["Pid"],
                port=item["port"], sha=item["sha"])


def respond(value):
    print(json.dumps(value), flush=True)


class Window:
    def __init__(self, agent, live, session, web, pg, before):
        self.agent, self.live, self.session = agent, live, session
        self.name = agent.name
        self.proof = dict(web, session=session)
        self.pg, self.before = pg, before
        self.postgres = pg_handoff.Postgres(self.name, session, pg, before)
        self.policy = broker.policy()
        self.commissioned = False
        self.lsn = None
        self.reverse = reverse.Reverse(self.name, session, before)
        self.jobs = background.owners(self.name, live)
        self.digest = background.candidate(self.name, session, live) if self.name in MAIN else None
        self.phase = "ready"
        require(not os.path.lexists(ROOT / "maintenance-jobs.json"), "unfinished handoff")

    def unchanged(self):
        require(originals(self.name) == self.before and database(self.name) == self.pg
                and background.owners(self.name, self.live) == self.jobs, "original owners changed")
        return True

    def admission(self, operation):
        return self.agent.handle(dict(op="maintenance_admission", id=self.live,
                                      operation=operation, session=self.session))

    def stopped(self):
        require(self.admission("paused") and idle(self.name) and not any(jobs.inventory())
                and database(self.name) == self.pg, "maintenance no longer isolated")
        for owner in self.jobs.values():
            jobs.stopped(owner["id"])

    def handle(self, op, lsn=None):
        port = self.proof["port"]
        if op == "pin" and self.phase == "ready":
            require(dict(inspect(self.agent, self.live), session=self.session) == self.proof, "Web changed")
            persist(MARK, json.dumps(self.proof, sort_keys=True).encode())
            self.phase = "pinned"
            return True
        if op == "unchanged" and self.phase in ("ready", "pinned", "withdrawn", "pausing", "paused"):
            return self.unchanged()
        require(json.loads(trusted(MARK).read_bytes()) == self.proof, "different Web session")
        if op == "withdraw" and self.phase == "pinned":
            self.phase = "withdrawn"
            self.agent.route("withdraw", {"from": port})
            return True
        if op == "pause" and self.phase == "withdrawn":
            self.phase = "pausing"
            self.admission("pause")
            self.phase = "paused"
            return True
        if op == "drained" and self.phase == "paused":
            route = self.agent.route("status", {})
            return (self.admission("paused") and not any(route["requests"].values()) and idle(self.name))
        if op == "resume" and self.phase in ("pinned", "withdrawn", "pausing", "paused", "serving"):
            if self.phase == "serving":
                require(join.healthy(self) and self.admission("resume"), "controlled admission resume failed")
            if self.phase == "pausing":
                self.admission("pause")
            if self.phase in ("pausing", "paused"):
                require(self.admission("resume"), "admission resume failed")
            self.phase = "resumed"
            return True
        if op == "restore" and self.phase == "resumed":
            state = self.agent.route("status", {})
            require(state["active"] == port, "port moved")
            if state["withdrawn"]:
                for _ in range(45):
                    current = stage.inspect(self.proof["container"])
                    require(current["State"]["Pid"] == self.proof["pid"] and
                            current["State"]["StartedAt"] == self.proof["started"], "Web changed on resume")
                    if current["State"]["Health"]["Status"] == "healthy":
                        break
                    time.sleep(1)
                self.agent.route("restore", {"from": port})
            self.phase = "restored"
            return True
        if op == "clear" and self.phase == "restored":
            if self.commissioned:
                join.finish(self)
            MARK.unlink()
            stage.sync_dir(ROOT)
            self.phase = "ready"
            return True
        if op == "stop_jobs" and self.phase == "paused":
            require(self.handle("drained"), "requests remain")
            self.unchanged()
            self.phase = "stopping"
            background.drain(self.name, self.live, self.session, self.jobs, self.digest)
            self.phase = "stopped"
            return True
        if self.phase in ("stopped", "isolated", "revoked", "opening", "sealed"):
            self.stopped()
            if op == "quiet" and self.name == OLD and self.phase == "stopped":
                reverse.quiet()
                return True
            if op == "disconnect" and self.phase == "stopped":
                reverse.relays(self.name, False)
                self.phase = "isolated"
                return True
            if op == "watermark" and self.name == OLD and self.phase == "isolated":
                return reverse.watermark()
            if op == "revoke" and self.phase == "isolated":
                self.reverse.revoke()
                self.phase = "revoked"
                return True
            if op == "open" and self.name == reverse.SG and self.phase == "revoked":
                self.phase = "opening"
                self.reverse.open(lsn)
                return True
            if op == "prove" and ((self.name == OLD and self.phase == "revoked") or
                                  (self.name == reverse.AUX and self.phase == "isolated")):
                reverse.prove(self.name, self.pg["system"], lsn)
                return True
            if op == "seal" and self.name == reverse.SG and self.phase == "opening":
                self.reverse.seal()
                self.phase = "sealed"
                return True
            if op == "rollback_check":
                if self.phase in ("revoked", "sealed"):
                    self.reverse.revoked()
                if self.name == reverse.SG:
                    reverse.hba(False)
                    require(reverse.HBA.read_bytes() == self.reverse.original, "candidate HBA differs")
                if self.name == OLD:
                    reverse.watermark()
                return self.phase in ("revoked", "isolated", "sealed")
            if op == "restore_grant" and self.phase in ("revoked", "sealed"):
                self.reverse.restore()
                self.phase = "isolated"
                return True
            if op == "reconnect" and self.phase == "isolated":
                require(originals(self.name) == self.before, "original authorization changed")
                reverse.relays(self.name, True)
                self.phase = "stopped"
                return True
            if op == "restart_jobs" and self.phase == "stopped":
                require(originals(self.name) == self.before, "original authorization changed")
                self.jobs = background.restart(self.name, self.session, self.live, self.jobs, self.digest)
                self.phase = "paused"
                return True
        if op == "save_pg" and self.phase == ("revoked" if self.name == OLD else
                                              "sealed" if self.name == reverse.SG else "isolated"):
            require(self.handle("rollback_check") and reverse.position(lsn) > 8192, "pre-adoption check failed")
            self.postgres.save()
            self.lsn = lsn
            self.phase = "saved"
            return True
        return self.managed(op)

    def managed(self, op):
        require(self.admission("paused") and idle(self.name), "maintenance barrier lost")
        if self.phase == "saved" and op == "stop_pg":
            self.stopped()
            if self.name in MAIN:
                self.reverse.revoked()
            self.postgres.stop_legacy()
            self.phase = "offline"
        elif self.phase == "offline" and op == "prepare_pg":
            self.postgres.prepare()
            self.phase = "masked"
        elif self.phase == "masked" and op == "start_pg":
            self.postgres.start()
            self.phase = "started"
        elif self.phase == "started" and op == "stream":
            return self.postgres.stream(self.lsn)
        elif self.phase == "started" and op == "adopt":
            self.postgres.adopt()
            self.phase = "adopted"
        elif self.phase == "adopted" and op == "peers":
            self.postgres.peers()
        elif self.phase == "adopted" and op == "ready":
            if not self.postgres.ready(self.lsn):
                return False
            self.phase = "verified"
        elif self.phase == "verified" and op == "enroll":
            if self.name in MAIN:
                join.enroll(self)
            self.phase = "enrolled"
        elif self.phase == "enrolled" and op == "arm":
            require(self.postgres.ready(self.lsn), "database no longer ready")
            join.activate(self)
            self.phase = "armed"
        elif self.phase == "armed" and op == "route":
            if not join.route(self):
                return False
            self.phase = "routed"
        elif self.phase == "routed" and op == "launch":
            join.launch(self)
            self.phase = "launched"
        elif self.phase == "launched" and op == "healthy":
            return join.healthy(self)
        elif self.phase == "launched" and op == "boot":
            join.boot(self)
            self.phase = "enabled"
        elif self.phase == "enabled" and op == "open_jobs":
            join.reopen(self)
            self.phase = "serving"
            self.commissioned = True
        else:
            raise ValueError("invalid maintenance transition")
        return True


def serve(name, live, session="", tip=""):
    require((not session or re.fullmatch("[a-f0-9]{32}", session))
            and (not tip or (session and re.fullmatch("[a-f0-9]{40}", tip))), "invalid maintenance identity")
    require(os.geteuid() == 0 and __debug__ and name in HOSTS and re.fullmatch("[a-f0-9]{64}", live)
            and trusted(ROOT / "host").read_text().strip() == name, "incorrect session")
    os.umask(0o077)
    os.chdir("/opt/xingzhi/rollout-trio")
    with ExitStack() as stack:
        lock(stack, name, live, session, tip)
        if session and name == OLD:
            stack.enter_context(jobs.exclusive())
        agent = Agent(name)
        before = originals(name)
        pg = database(name)
        web = inspect(agent, live)
        window = Window(agent, live, session, web, pg, before) if session else None
        respond(dict(node=name, database=pg, version=approved(live)["version"], port=web["port"],
                     pair=window.digest if window else None,
                     inventory=hashlib.sha256(json.dumps(broker.policy()["members"], sort_keys=True).encode()).hexdigest(),
                     programs={
                         f: stage.checksum(Path(__file__).with_name(f)) for f in
                         checkpoint.PROGRAMS}))
        while True:
            line = sys.stdin.buffer.readline(2049)
            require(len(line) <= 2048 and line.endswith(b"\n"), "lost operator")
            req = json.loads(line)
            if req == {"op": "finish"}:
                if window and window.commissioned:
                    require(window.phase == "ready" and join.healthy(window)
                            and window.postgres.ready(window.lsn) and inspect(agent, live) == web,
                            "commissioning verification failed")
                    respond(True)
                    return
                if window:
                    require(window.phase == "ready" and window.unchanged(), "unfinished maintenance")
                require(originals(name) == before and database(name) == pg and inspect(agent, live) == web,
                        "changed during inspection")
                respond(True)
                return
            if tip and req["op"] == "maintenance_probe":
                respond(agent.handle(req))
                continue
            if tip and set(req) in ({"op"}, {"op", "lsn"}):
                try:
                    value = window.handle(req["op"], req.get("lsn"))
                except Exception as error:
                    frames = traceback.extract_tb(error.__traceback__)[-5:]
                    respond(dict(failure=type(error).__name__, phase=window.phase,
                                 where=[Path(f.filename).name + "#" + str(f.lineno) for f in frames]))
                else:
                    respond(value)
                continue
            require(req["op"] == "probe" or (req["op"] == "control" and req["action"] in ("status", "probe")),
                    "inspection only")
            respond(agent.handle(req))


if __name__ == "__main__":
    serve(*sys.argv[1:])
