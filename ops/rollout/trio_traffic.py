"""Prove both live ingresses through their actual routers. Do not reload Caddy."""

from collections import Counter
from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys
import time

from traffic import Throttled, Unsafe, Unhealthy, control, status


SG = "vps-contabo"
OLD = "vps"
AUX = "vps-1"
EDGES = (SG, OLD)
WEIGHTS = {SG: 7, OLD: 3, AUX: 1}
CADDY = {
    SG: ("/usr/local/lib/xz-sg-edge/Caddyfile",
         "7fb873b801dcfd7e9eccde8fafb501fa235a9d4badb1478f021b8b97e6346c05"),
    OLD: ("/opt/starlace-edge/Caddyfile",
          "2951f04e452e4343c35afc85d1f72a2e5c2abf410533ff27cd5ba6c74fa3512e"),
}
ROUTER = {
    SG: ("xingzhi-rapid-router", 19433),
    OLD: ("generation-router", 19333),
    AUX: ("generation-router", 19333),
}


def require(ok, reason):
    if not ok:
        raise Unsafe(reason)


def run(*args):
    return subprocess.run(
        args, check=True, text=True, capture_output=True, timeout=10
    ).stdout.strip()


def service_pid(service):
    pid = int(run("systemctl", "show", service, "-p", "MainPID", "--value"))
    require(pid > 1, "inactive service")
    return pid


def edge_pid(name):
    if name == SG:
        return service_pid("xz-sg-edge.service")
    pid = int(run("docker", "inspect", "--type=container", "-f",
                  "{{.State.Pid}}", "starlace-edge-proxy-1"))
    require(pid > 1, "old ingress is down")
    return pid


@contextmanager
def ingress(name):
    require(name in EDGES, "not a production ingress")
    path, expected = CADDY[name]
    pid = edge_pid(name)
    process = Path("/proc") / str(pid)
    require(hashlib.sha256(Path(path).read_bytes()).hexdigest() == expected,
            "unexpected Caddy routing policy")
    if name == SG:
        require((process / "exe").samefile(Path(path).with_name("caddy")),
                "wrong Singapore ingress")
    else:
        require((process / "root/etc/caddy/Caddyfile").samefile(path),
                "wrong old ingress mount")
    # The old Caddy and its Tunnel share a private network namespace.
    # Restore the original namespace even on a throttled or failed probe.
    with open("/proc/self/ns/net", "rb") as original, (process / "ns/net").open("rb") as net:
        if name == OLD:
            os.setns(net.fileno(), os.CLONE_NEWNET)
        try:
            listeners = run("ss", "-Hltnp", "sport", "=", ":3333").splitlines()
            require(len(listeners) == 1 and listeners[0].split()[3] == "127.0.0.1:3333"
                    and f"pid={pid}," in listeners[0], "ambiguous live ingress")
            yield
        finally:
            if name == OLD:
                os.setns(original.fileno(), os.CLONE_NEWNET)
    require(edge_pid(name) == pid, "ingress restarted during probe")


def probe(name, tag, count):
    require(isinstance(tag, str) and re.fullmatch("[0-9a-f]{32}", tag), "bad probe tag")
    require(type(count) is int and 0 < count <= sum(WEIGHTS.values()), "bad probe count")
    with ingress(name):
        return [status(3333, tag) for _ in range(count)]


def port_number(port):
    return type(port) is int and 20000 <= port < 30000


def pending(state, port):
    requests = state.get("requests")
    require(isinstance(requests, dict) and all(
        isinstance(k, str) and re.fullmatch("2[0-9]{4}", k)
        and type(v) is int and v >= 0 for k, v in requests.items()
    ), "unverified in-flight counters")
    return requests.get(str(port), 0)


def idle(name):
    """Only the generation being replaced. Other ports can still stream."""
    require(name in ROUTER, "unknown router")
    service, listen = ROUTER[name]
    path = f"/var/lib/{service}/control.sock"
    pid = service_pid(service + ".service")
    first = control(path)
    port = first["active"]
    require(port_number(port), "bad generation port")
    if pending(first, port):
        return False
    listeners = run("ss", "-Hltnp", "sport", "=", f":{listen}").splitlines()
    require(len(listeners) == 1 and f"pid={pid}," in listeners[0]
            and listeners[0].split()[3] == f"127.0.0.1:{listen}", "wrong generation router")
    # Generation-router counts the entire proxy.ServeHTTP, including SSE and
    # WebSockets. It disables keepalives to the application. Check local peers
    # as additional evidence, never as a substitute for its request counter.
    rows = run("ss", "-Htanp", "dport", "=", f":{port}").splitlines()
    for line in rows:
        fields = line.split()
        require(len(fields) >= 5, "unknown TCP socket")
        if fields[4] == f"127.0.0.1:{port}" and fields[0] != "TIME-WAIT":
            return False
    last = control(path)
    require(service_pid(service + ".service") == pid and last["active"] == port
            and last["withdrawn"] is first["withdrawn"], "router changed during drain")
    return pending(last, port) == 0


class WeightSkew(Unsafe):
    """All probes accounted for on both ingresses, but the weights did not match."""


class Traffic:
    def __init__(self, nodes, timeout=35):
        require(set(nodes) in (set(WEIGHTS), set(EDGES)), "both main nodes required")
        self.nodes = {name: nodes[name] for name in WEIGHTS if name in nodes}
        self.timeout = timeout
        self.withdrawal = None

    def _fenced(self):
        if AUX not in self.nodes:
            require(all(self.nodes[e].blocked() is True for e in EDGES),
                    "auxiliary node not isolated on both ingresses")

    def _proof(self, versions, withdrawn, attempt):
        self._fenced()
        count = sum(WEIGHTS[n] for n in self.nodes)
        proof = {}
        ports = {}
        for edge in EDGES:
            tag = secrets.token_hex(16)
            for name, node in self.nodes.items():
                state = node.control("probe", tag=tag)
                require(state.get("probe") == [tag, 0] and port_number(state.get("active"))
                        and state.get("withdrawn") is (name == withdrawn),
                        "inconsistent router before probe")
                ports.setdefault(name, state["active"])
                require(ports[name] == state["active"], "router advanced between entries")
            try:
                seen = self.nodes[edge].probe(tag, count)
            except Throttled as error:
                raise Throttled("probe budget exhausted, defer until the next rate window") from error
            except Unhealthy as error:
                raise Unsafe("cannot attribute ingress health failure") from error
            require(isinstance(seen, list) and len(seen) == count
                    and all(isinstance(v, str) for v in seen), "missing ingress response")
            hits = {}
            expected = Counter()
            for name, node in self.nodes.items():
                state = node.control()
                result = state.get("probe")
                require(state.get("active") == ports[name]
                        and state.get("withdrawn") is (name == withdrawn),
                        "route changed during probe")
                require(isinstance(result, list) and len(result) == 2 and result[0] == tag
                        and type(result[1]) is int and result[1] >= 0,
                        "concurrent or invalid probe")
                hits[name] = result[1]
                expected[versions[name]] += result[1]
            require(sum(hits.values()) == count, "missing or repeated admission")
            require(Counter(seen) == expected, "response versions disagree with router hits")
            print(f"ingress={edge} attempt={attempt} withdrawn={withdrawn} hits={hits}",
                  file=sys.stderr, flush=True)
            proof[edge] = hits
        self._fenced()
        return proof

    def wait(self, versions, withdrawn=None):
        require(set(versions) == set(self.nodes)
                and all(isinstance(v, str) and v for v in versions.values()),
                "incomplete live version inventory")
        require(withdrawn is None or withdrawn in self.nodes, "unknown withdrawal")
        deadline = time.monotonic() + self.timeout
        # Interleaved customer traffic can advance the WRR cursor. Only repeat
        # read-only status probes. Missing evidence or a changed tag is fatal.
        for attempt in range(3):
            proof = self._proof(versions, withdrawn, attempt + 1)
            if withdrawn is None:
                expected = {n: WEIGHTS[n] for n in self.nodes}
                if AUX not in self.nodes:
                    require(all(all(hits.values()) for hits in proof.values()),
                            "primary missing from isolated ingress")
                if all(hits == expected for hits in proof.values()):
                    return proof
            elif all((n == withdrawn) == (h == 0)
                     for hits in proof.values() for n, h in hits.items()):
                return proof
            if attempt == 2 and withdrawn is None and time.monotonic() < deadline:
                raise WeightSkew("ingress routing did not converge")
            if attempt == 2 or time.monotonic() >= deadline:
                raise Unsafe("ingress routing did not converge")
            time.sleep(2)

    def _drain(self, name, source):
        node = self.nodes[name]
        deadline = time.monotonic() + self.timeout
        samples = 0
        while True:
            route = node.control()
            require(route["active"] == source and route["withdrawn"] is True,
                    "withdrawal changed during drain")
            if not pending(route, source) and node.idle() is True:
                samples += 1
                if samples == 2:
                    return
            else:
                samples = 0
            if time.monotonic() >= deadline:
                raise Unsafe("generation still draining")
            time.sleep(0.5)

    def switch(self, name, source_port, target, versions, confirm):
        self.withdrawal = None
        require(name in self.nodes and port_number(source_port)
                and port_number(target["port"]) and target["port"] != source_port,
                "invalid generation change")
        self._fenced()
        node = self.nodes[name]
        state = node.control()
        require(state["active"] in (source_port, target["port"]), "unknown active generation")
        for peer, other in self.nodes.items():
            if peer != name:
                require(other.control()["withdrawn"] is False, "another router is withdrawn")
        node.check(target)
        if state["active"] == source_port:
            try:
                if not state["withdrawn"]:
                    node.control("withdraw", **{"from": source_port})
                # Existing active checks run every two seconds, fail twice.
                time.sleep(5)
                self.withdrawal = self.wait(versions, withdrawn=name)
                self._drain(name, source_port)
                node.check(target)
                self._fenced()
                confirm()
                current = node.control()
                require(current["active"] == source_port and current["withdrawn"] is True
                        and pending(current, source_port) == 0, "late admission or route change")
                node.control("switch", **{"from": source_port, "to": target["port"]})
            except Exception:
                # A lost switch acknowledgement can conceal a successful
                # generation change. Never restore or retire an unknown port.
                current = node.control()
                if current["active"] == source_port and current["withdrawn"] is True:
                    node.control("restore", **{"from": source_port})
                raise
        current = node.control()
        require(current["active"] == target["port"], "unconfirmed generation switch")
        if current["withdrawn"]:
            self._fenced()
            node.control("restore", **{"from": target["port"]})
            time.sleep(2.5)
        versions[name] = target["version"]
        node.check(target)
        return self.wait(versions)



FENCE_UNIT = "xz-rollout-aux-fence.service"
FENCE_PATH = Path("/etc/systemd/system") / FENCE_UNIT
FENCE_MARK = "xz-rollout-aux-fence"


def fence_spec(name):
    require(name in EDGES, "only an ingress can fence the auxiliary gateway")
    # Old Caddy reaches this address through xz-edge-primary-fast (socat).
    # Both Caddys have upstream keepalive disabled. Existing sockets must live.
    address = "10.79.43.1" if name == OLD else "10.79.45.3"
    rule = (f"-d {address}/32 -p tcp --dport 14334 --syn -m conntrack "
            f"--ctstate NEW -m comment --comment {FENCE_MARK} -j REJECT "
            "--reject-with tcp-reset")
    before = ("starlace-edge-gate.timer docker.service" if name == OLD
              else "xz-sg-edge.service xz-sg-tunnel.service")
    ipt = "/usr/sbin/iptables -w 5"
    unit = f"""[Unit]
Description=Keep new ingress connections off the auxiliary gateway
DefaultDependencies=no
After=local-fs.target ufw.service
Before={before} shutdown.target
Conflicts=shutdown.target
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -ec '{ipt} -C OUTPUT {rule} || {ipt} -I OUTPUT 1 {rule}'
ExecStop={ipt} -D OUTPUT {rule}
[Install]
WantedBy=multi-user.target
"""
    return rule.split(), unit.encode()


def fence_active(name):
    rule, unit = fence_spec(name)
    lines = run("iptables", "-w", "5", "-S", "OUTPUT").splitlines()
    matches = [i for i, line in enumerate(lines) if FENCE_MARK in line]
    fields = run("systemctl", "show", FENCE_UNIT, "-p", "LoadState", "-p", "FragmentPath",
                 "-p", "DropInPaths", "-p", "NeedDaemonReload", "-p", "UnitFileState",
                 "-p", "ActiveState")
    state = dict(s.split("=", 1) for s in fields.splitlines() if "=" in s)
    if not os.path.lexists(FENCE_PATH):
        require(state.get("LoadState") == "not-found" and not matches, "unowned fence")
        return False
    require(FENCE_PATH.resolve() == FENCE_PATH and FENCE_PATH.is_file()
            and FENCE_PATH.stat().st_uid == 0 and not FENCE_PATH.stat().st_mode & 0o022
            and FENCE_PATH.stat().st_nlink == 1 and FENCE_PATH.read_bytes() == unit
            and state.get("LoadState") == "loaded"
            and state.get("FragmentPath") == str(FENCE_PATH)
            and not state.get("DropInPaths") and state.get("NeedDaemonReload") == "no",
            "auxiliary fence drift")
    pair = state.get("UnitFileState"), state.get("ActiveState")
    if pair == ("disabled", "inactive") and not matches:
        return False
    require(pair == ("enabled", "active") and len(matches) == 1, "partial auxiliary fence")
    # A prior catch-all ACCEPT could bypass even an otherwise correct rule.
    for line in lines[:matches[0]]:
        require(not line.startswith("-A OUTPUT ") or " -j ACCEPT" not in line
                or (" --dport " in line and " --dport 14334 " not in line),
                "auxiliary fence may be bypassed")
    run("iptables", "-w", "5", "-C", "OUTPUT", *rule)
    return True


def fence(name, blocked):
    """Caller holds the release lock. Never flush a chain or reload ingress."""
    require(type(blocked) is bool, "explicit auxiliary fence decision required")
    if fence_active(name) == blocked:
        return blocked
    if blocked:
        _, unit = fence_spec(name)
        if not os.path.lexists(FENCE_PATH):
            fd = os.open(FENCE_PATH, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o644)
            with os.fdopen(fd, "wb") as file:
                file.write(unit)
                file.flush()
                os.fsync(file.fileno())
            directory = os.open(FENCE_PATH.parent, os.O_RDONLY | os.O_DIRECTORY)
            try:
                os.fsync(directory)
            finally:
                os.close(directory)
            run("systemd-analyze", "verify", str(FENCE_PATH))
            run("systemctl", "daemon-reload")
        run("systemctl", "enable", "--now", FENCE_UNIT)
    else:
        run("systemctl", "disable", "--now", FENCE_UNIT)
    require(fence_active(name) == blocked, "unconfirmed auxiliary fence transition")
    return blocked


def blocked(name):
    return fence_active(name)


def maintenance_probe(port, tag):
    import http.client
    require(re.fullmatch("[a-f0-9]{32}", tag), "invalid maintenance probe")
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=3)
    try:
        conn.request("GET", "/api/status?probe=" + tag, headers={"Host": "starlace-ai.com"})
        return conn.getresponse().status
    finally:
        conn.close()


def maintenance_isolated(nodes, ports):
    """Only for a planned full pause. Ordinary withdrawals still require live weighted traffic."""
    require(set(nodes) == set(ports) == set(WEIGHTS), "all three routers required")
    for edge in EDGES:
        tag = secrets.token_hex(16)
        for name, peer in nodes.items():
            state = peer.control("probe", tag=tag)
            require(state["withdrawn"] is True and state["active"] == ports[name] and
                    state["probe"] == [tag, 0], "unverified maintenance withdrawal")
        code = nodes[edge].call("maintenance_probe", tag=tag)
        require(code in (200, 503), "unexpected maintenance probe result")
        hits = 0
        for name, peer in nodes.items():
            state = peer.control()
            require(state["withdrawn"] is True and state["active"] == ports[name] and
                    state["probe"][0] == tag and type(state["probe"][1]) is int and
                    state["probe"][1] in (0, 1), "ambiguous maintenance probe")
            hits += state["probe"][1]
        if code == 200:
            require(hits == 1, "unknown live router")
            return False
        require(hits == 0, "maintenance response came from an application")
    return True
