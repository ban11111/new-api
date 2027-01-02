"""One-time quorum transitions. Only run with the offline workstation identity."""
import base64
from contextlib import ExitStack, contextmanager
import json
from pathlib import Path
import re
import subprocess
import tempfile
import time

from fencing import Election
from providers import Instance

CLUSTER = 9463658733095096652
HOSTS = ("vps", "vps-contabo", "vps-1")


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def compact(value):
    return json.dumps(value, separators=(",", ":"), sort_keys=True)


def configuration(paused):
    return dict(pause=paused, ttl=60, loop_wait=5, retry_timeout=5, primary_stop_timeout=10,
                synchronous_mode=True, synchronous_mode_strict=True, synchronous_node_count=1,
                check_timeline=True, failsafe_mode=False, postgresql=dict(
                    use_pg_rewind=True, use_slots=not paused, parameters=dict(
                        synchronous_commit="remote_apply", wal_log_hints="on", full_page_writes="on",
                        max_connections=100, max_locks_per_transaction=64, max_prepared_transactions=0,
                        max_replication_slots=10, max_wal_senders=10, max_worker_processes=8, wal_level="replica", wal_keep_size="512MB")))


class RevisionChanged(RuntimeError):
    """The compare failed and the transaction did not write anything."""


class Quorum:
    def __init__(self, run, cluster, scope, system, members, session, hosts=HOSTS):
        require(re.fullmatch("[0-9a-f]{32}", session) and re.fullmatch("[a-z0-9]+", scope)
                and re.fullmatch("[0-9]{16,21}", system) and set(hosts) == set(members)
                and len({(m.provider, m.number) for m in members.values()}) == 3, "invalid inventory")
        self.run = run
        self.cluster = int(cluster)
        self.election = Election(None, scope, system, members)
        self.prefix = self.election.prefix
        self.hosts = hosts
        self.initial = {"initialize": system, "config": compact(configuration(True)),
                        "maintenance": session, "last-writer": compact(self.election.record(hosts[0])),
                        "boot-policy": compact(self.election.policy())}

    def read(self):
        result = self.run("get", self.prefix, "--prefix")
        require(result["header"]["cluster_id"] == self.cluster, "wrong quorum")
        rows = {}
        for item in result.get("kvs", []):
            key = base64.b64decode(item["key"], validate=True).decode()
            require(key.startswith(self.prefix), "wrong scope")
            rows[key[len(self.prefix):]] = (base64.b64decode(item.get("value", ""), validate=True).decode(),
                                            item["mod_revision"], item.get("lease", 0))
        return rows

    def transition(self, rows, updates):
        # Pin old values by modification revision, including absent keys. Never
        # repeat an ambiguous transaction. Read back before any following step.
        keys = {*self.initial, "leader", "sync", "power-enabled", "failover", *updates,
                *("members/" + h for h in self.hosts)}
        lines = []
        for key in sorted(keys):
            path = self.prefix + key
            lines.append(f'mod("{path}") = "{rows[key][1]}"' if key in rows
                         else f'version("{path}") = "0"')
        lines.append("")
        for name, value in updates.items():
            path = self.prefix + name
            lines.append(f"del {path}" if value is None else f"put {path} {json.dumps(value)}")
        result = self.run("txn", data="\n".join(lines) + "\n\n\n")
        require(result["header"]["cluster_id"] == self.cluster, "wrong quorum")
        if result.get("succeeded") is not True:
            require(not result.get("responses") and not result.get("succeeded"), "ambiguous transaction")
            raise RevisionChanged("quorum changed during transition")
        after = self.read()
        for key, value in updates.items():
            require((key not in after) if value is None else
                    after[key] == (value, result["header"]["revision"], 0), "transition readback changed")
        return after

    def initialize(self):
        require(not self.read(), "quorum namespace already in use")
        after = self.transition({}, self.initial)
        require(set(after) == set(self.initial), "unexpected concurrent writer")
        return after["initialize"][1]

    def original(self, paused, *, synchronous):
        rows = self.read()
        expected = dict(self.initial, config=compact(configuration(paused)))
        for k, value in expected.items():
            require(rows[k][0] == value and not rows[k][2], "maintenance policy changed")
        require(not any(key in ("power-enabled", "failover") or key.startswith(("power-attempt/", "fence-nonces/"))
                        for key in rows), "unexpected power or promotion activity")
        require({n[8:] for n in rows if n.startswith("members/")} == set(self.hosts), "unexpected members")
        writer, peer, aux = self.hosts
        require(rows["leader"][0] == writer and rows["leader"][2], "original lease missing")
        leases = set()
        for name in self.hosts:
            value, _, lease = rows["members/" + name]
            member = json.loads(value)
            require(lease and lease not in leases and (lease == rows["leader"][2]) == (name == writer)
                    and member["state"] == "running" and member["role"] == ("primary" if name == writer else "replica")
                    and bool(member.get("tags", {}).get("nofailover")) == (name == aux)
                    and bool(member.get("pause")) == paused, "member role or lease mismatch")
            leases.add(lease)
        if synchronous:
            sync = json.loads(rows["sync"][0])
            require(sync["leader"] == writer and sync["sync_standby"] == peer, "wrong synchronous candidate")
        return rows

    def activate(self):
        rows = self.original(True, synchronous=False)
        lease = rows["leader"][2]
        for attempt in range(5):
            try:
                self.transition(rows, {"config": compact(configuration(False))})
                return lease
            except RevisionChanged:
                if attempt == 4:
                    raise
                time.sleep(0.2)
                current = self.original(True, synchronous=False)
                require(all(rows[k] == current[k] for k in (*self.initial, "leader"))
                        and all(rows["members/" + n][2] == current["members/" + n][2] for n in self.hosts),
                        "adoption identity changed")
                rows = current

    def enable_fencing(self, lease):
        rows = self.original(False, synchronous=True)
        require(rows["leader"][2] == lease, "leadership changed")
        return self.transition(rows, {"maintenance": None, "power-enabled": self.initial["boot-policy"]})


@contextmanager
def workstation(ctl, system, session):
    directory = Path.home() / ".config/starlace/fencing"
    certs = directory / "quorum-pki"
    members = {h: Instance(**v) for h, v in json.loads((directory / "instances.json").read_bytes()).items()}
    require(system == "7720550174238606037" and set(members) == set(HOSTS), "wrong deployment")
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as stack:
        endpoints = []
        for i, host in enumerate(HOSTS):
            port = 42471 + i
            sock = str(Path(tmp) / str(i))
            subprocess.run(["ssh", "-oBatchMode=yes", "-oConnectTimeout=8", "-oExitOnForwardFailure=yes",
                            "-M", "-S", sock, "-fNT", "-L", f"127.0.0.1:{port}:127.0.0.1:2379", host],
                           check=True, timeout=15)
            stack.callback(subprocess.run, ["ssh", "-S", sock, "-O", "exit", host],
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=8)
            endpoints.append(f"https://127.0.0.1:{port}")

        def command(*args, data=None):
            env = dict(ETCDCTL_API="3", ETCDCTL_CACERT=str(certs / "local.pem"),
                       ETCDCTL_CERT=str(certs / "root.crt"), ETCDCTL_KEY=str(certs / "root.key"),
                       ETCDCTL_ENDPOINTS=",".join(endpoints), ETCDCTL_COMMAND_TIMEOUT="10s")
            result = subprocess.run([str(ctl), "-w", "json", *args], input=data or "", text=True,
                                    capture_output=True, env=env, timeout=14)
            require(result.returncode == 0, "administrator quorum command failed")
            return json.loads(result.stdout)

        statuses = [s["Status"] for s in command("endpoint", "status")]
        ids = {s["header"]["member_id"] for s in statuses}
        leaders = {s["leader"] for s in statuses}
        require(len(statuses) == len(ids) == 3 and len(leaders) == 1 and leaders <= ids
                and all(s["header"]["cluster_id"] == CLUSTER and not s.get("errors")
                        and not s.get("isLearner") for s in statuses), "unhealthy quorum")
        yield Quorum(command, CLUSTER, "xz", system, members, session)
