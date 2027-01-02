"""Administrative maintenance session. Hold both deployment and process identities."""
from contextlib import ExitStack
import fcntl
import json
import os
from pathlib import Path
import re
import subprocess
import sys

sys.path[:0] = ["/opt/xz-ha", "/opt/xingzhi/rollout-trio"]
import legacy_units
from controller import Journal, require
from trio_manifest import ROOT, HOSTS, MAIN, trusted, approved, target, key
from trio_node import Agent
import trio_stage as stage

GRANT = Path("/etc/xz-pg-restart.json")
OLD = "vps"
CHECKOUT = Path("/opt/arcbridge-fde-ha-81e8fdbf/checkout")


def lock(stack, name, live):
    if name == OLD:
        journal = Journal(ROOT)
        stack.enter_context(journal.lock())
        state = journal.read()
        require(key(state["live"]) == live == state["rollback_verified"] and not any(
            state.get(k) for k in ("pending", "running", "trial", "retired", "offline",
                                   "behind", "interrupted", "auto_aux", "frozen")), "unsafe queue")
    fd = stack.enter_context(open("/opt/xingzhi/.codex-gateway.lock", "a"))
    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    if name in MAIN:
        directory = os.open(CHECKOUT, os.O_DIRECTORY | os.O_NOFOLLOW)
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


def serve(name, live):
    require(os.geteuid() == 0 and __debug__ and name in HOSTS and re.fullmatch("[a-f0-9]{64}", live)
            and trusted(ROOT / "host").read_text().strip() == name, "incorrect session")
    os.umask(0o077)
    os.chdir("/opt/xingzhi/rollout-trio")
    with ExitStack() as stack:
        lock(stack, name, live)
        agent = Agent(name)
        before = originals(name)
        pg = database(name)
        web = inspect(agent, live)
        respond(dict(node=name, database=pg, version=approved(live)["version"], port=web["port"]))
        while True:
            line = sys.stdin.buffer.readline(2049)
            require(len(line) <= 2048 and line.endswith(b"\n"), "lost operator")
            req = json.loads(line)
            if req == {"op": "finish"}:
                require(originals(name) == before and database(name) == pg and inspect(agent, live) == web,
                        "changed during inspection")
                respond(True)
                return
            require(req["op"] == "probe" or (req["op"] == "control" and req["action"] in ("status", "probe")),
                    "inspection only")
            respond(agent.handle(req))


if __name__ == "__main__":
    serve(*sys.argv[1:])
