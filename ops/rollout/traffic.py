"""Control two trusted loopback routers. Never retry a business request."""

import http.client
import json
import secrets
import socket
import time
import urllib.parse


# One full cycle of the configured 4:1 weighted round robin per ingress.
PROBES = 5


class Unsafe(RuntimeError):
    """An observation is missing or inconsistent. Stop changing traffic."""


class Throttled(Unsafe):
    """No health verdict is possible until the shared window resets."""


class Unhealthy(RuntimeError):
    """The expected generation failed independent health checks."""


class LocalSocket(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("localhost", timeout=3)
        self.path = str(path)

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


def control(path, action="status", **params):
    conn = LocalSocket(path)
    try:
        method = "GET" if action == "status" else "POST"
        conn.request(method, "/" + action + "?" + urllib.parse.urlencode(params))
        response = conn.getresponse()
        if response.status != 200:
            raise Unsafe(f"router refused {action} ({response.status})")
        state = {"requests": {}}
        for line in response.read().decode().splitlines():
            key, value, *rest = line.split()
            if key == "requests":
                state[key][value] = int(rest[0])
            elif key == "active":
                state[key] = int(value)
            elif key == "withdrawn" and value in ("true", "false"):
                state[key] = value == "true"
            elif key == "probe":
                state[key] = [value, int(rest[0])]
            else:
                raise Unsafe("unknown router response")
        if not {"active", "withdrawn"} <= state.keys():
            raise Unsafe("incomplete router response")
        return state
    finally:
        conn.close()


def status(port, tag=None):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=3)
    try:
        conn.request(
            "GET",
            "/api/status" + ("?probe=" + tag if tag else ""),
            headers={"Host": "starlace-ai.com"},
        )
        response = conn.getresponse()
        if response.status == 429:
            raise Throttled("health probes throttled")
        if response.status != 200:
            raise Unhealthy(f"health HTTP {response.status}")
        data = json.loads(response.read())["data"]
        if data["setup"] is not True:
            raise Unhealthy("setup incomplete")
        return data["version"]
    finally:
        conn.close()


class Traffic:
    def __init__(self, nodes, timeout=35):
        if len(nodes) != 2:
            raise ValueError("expected primary and secondary in weight order")
        self.nodes = nodes
        self.timeout = timeout

    def probe(self, expected, withdrawn=None):
        # One random tag per entry. Count admissions at both routers, including
        # retries. Seeing a version alone cannot distinguish identical nodes.
        counts = []
        for edge in self.nodes:
            tag = secrets.token_hex(16)
            for node in self.nodes:
                node.control("probe", tag=tag)
            try:
                versions = edge.probe(tag)
            except Unhealthy as error:
                if withdrawn is not None:
                    return False
                raise Unsafe("cannot attribute ingress health failure") from error
            if len(versions) != PROBES or not set(versions) <= set(expected):
                raise Unsafe("unexpected release through ingress")
            hits = []
            for node in self.nodes:
                seen, count = node.control()["probe"]
                if seen != tag:
                    raise Unsafe("concurrent probe")
                hits.append(count)
            if sum(hits) != PROBES:
                raise Unsafe("missing or repeated probe")
            counts.append(hits)
        if withdrawn is None:
            return all(a > b > 0 for a, b in counts)
        return all(pair[withdrawn] == 0 for pair in counts)

    def wait(self, expected, withdrawn=None):
        deadline = time.monotonic() + self.timeout
        while time.monotonic() < deadline:
            if self.probe(expected, withdrawn):
                return
            time.sleep(5)
        raise Unsafe("ingress routing did not converge")

    def switch(self, index, source, target, versions, confirm):
        node = self.nodes[index]
        # Both Caddys check this same readiness signal. No config reload.
        state = node.control()
        if state["active"] not in (source, target["port"]):
            raise Unsafe("unexpected live generation")
        if self.nodes[1 - index].control()["withdrawn"]:
            raise Unsafe("peer is withdrawn")
        if state["active"] != target["port"]:
            node.check(target)
            node.control("withdraw", **{"from": source})
            try:
                # Two failed active checks at five-second intervals. Probing
                # while Caddy still routes here only consumes the API budget.
                time.sleep(10)
                self.wait(versions, index)
                node.check(target)
                confirm()
                node.control("switch", **{"from": source, "to": target["port"]})
            except Exception:
                # A lost response may hide a completed switch. Never blindly
                # reverse it. Only restore the original if it is still active.
                if node.control()["active"] == source:
                    node.control("restore", **{"from": source})
                raise
        node.control("restore", **{"from": target["port"]})
        versions[index] = target["version"]
        node.check(target)
        time.sleep(5)  # one successful health check to rejoin
        self.wait(versions)
