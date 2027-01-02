"""Offline trio rollout and rollback. Run inside the networkless rehearsal image."""

import base64
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
import contextlib
import hashlib
import http.client
import http.server
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import threading
import time
import unittest

from controller import require
from rehearse import Backend, Node, generation, launch
from traffic import Unsafe, status
from trio_traffic import AUX, EDGES, WEIGHTS, Traffic, pending, maintenance_isolated, maintenance_probe


class Endpoint(Node):
    def call(self, op, *, tag):
        require(op == "maintenance_probe", "unexpected maintenance command")
        return maintenance_probe(self.port, tag)

    def probe(self, tag, count):
        return [status(self.port, tag) for _ in range(count)]

    def idle(self):
        route = self.control()
        return pending(route, route["active"]) == 0


class Service(Backend):
    def end_headers(self):
        self.send_header("X-Rehearsal-Port", str(self.server.server_port))
        super().end_headers()

    def do_GET(self):
        if self.path != "/socket":
            return super().do_GET()
        key = self.headers["Sec-WebSocket-Key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
        self.protocol_version = "HTTP/1.1"
        self.close_connection = True
        self.send_response(101)
        self.send_header("Upgrade", "websocket")
        self.send_header("Connection", "Upgrade")
        self.send_header("Sec-WebSocket-Accept", base64.b64encode(hashlib.sha1(key.encode()).digest()).decode())
        self.end_headers()
        for _ in range(2):
            if self.rfile.read(2) != b"\x81\x85":
                return
            mask = self.rfile.read(4)
            data = self.rfile.read(5)
            self.wfile.write(b"\x81\x05" + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))
        self.wfile.write(b"\x88\x02\x03\xe8")
        require(self.rfile.read(2) == b"\x88\x82", "missing close acknowledgement")
        mask, data = self.rfile.read(4), self.rfile.read(2)
        require(bytes(b ^ mask[i] for i, b in enumerate(data)) == b"\x03\xe8", "wrong close code")


def send_frame(ws, data, opcode=0x81):
    mask = secrets.token_bytes(4)
    body = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
    ws.sendall(bytes([opcode, 0x80 | len(data)]) + mask + body)


def streams(stack, nodes):
    """Hold a full 7:3:1 round on each edge until the particular owner is withdrawn."""
    sse, sockets = defaultdict(list), defaultdict(list)
    for _ in range(sum(WEIGHTS.values())):
        conn = http.client.HTTPConnection("127.0.0.1", nodes[EDGES[0]].port, timeout=60)
        stack.callback(conn.close)
        conn.request("GET", "/stream", headers={"Host": "starlace-ai.com"})
        response = stack.enter_context(conn.getresponse())
        require(response.status == 200 and response.read(9) == b"data: 1\n\n", "SSE not established")
        sse[int(response.getheader("X-Rehearsal-Port"))].append(response)

        ws = stack.enter_context(socket.create_connection(("127.0.0.1", nodes[EDGES[1]].port), timeout=60))
        reader = stack.enter_context(ws.makefile("rb"))
        key = base64.b64encode(secrets.token_bytes(16))
        ws.sendall(b"GET /socket HTTP/1.1\r\nHost: starlace-ai.com\r\n"
                   b"Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\n"
                   b"Sec-WebSocket-Key: " + key + b"\r\n\r\n")
        require(reader.readline().startswith(b"HTTP/1.1 101 "), "WebSocket upgrade refused")
        headers = http.client.parse_headers(reader)
        expected = hashlib.sha1(key + b"258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest()
        require(headers["Sec-WebSocket-Accept"] == base64.b64encode(expected).decode(), "bad upgrade")
        send_frame(ws, b"first")
        require(reader.read(7) == b"\x81\x05first", "missing first WebSocket response")
        sockets[int(headers["X-Rehearsal-Port"])].append((ws, reader))
    return sse, sockets


def start(stack, root):
    version = generation(0)["version"]
    nodes = {name: Endpoint(i, root) for i, name in enumerate(WEIGHTS)}
    apps = {}
    for i, node in enumerate(nodes.values()):
        for n in range(2):
            port = 21000 + 10 * i + n
            app = http.server.ThreadingHTTPServer(("127.0.0.1", port), Service)
            apps[port] = app
            app.version = generation(n)["version"]
            app.failing = False
            app.release = threading.Event()
            stack.callback(app.server_close)
            stack.callback(app.shutdown)
            threading.Thread(target=app.serve_forever, args=(0.1,), daemon=True).start()
        launch(stack, "/router", "-listen", f"127.0.0.1:{19330+i}",
               "-initial", str(21000 + 10 * i), "-state", str(node.path))
    for i in range(3):
        deadline = time.monotonic() + 10
        while True:
            try:
                require(status(19330 + i) == version, "unexpected initial version")
                break
            except OSError:
                require(time.monotonic() < deadline, "router failed to start")
                time.sleep(0.05)

    # Same readiness header, two failures, one pass, and keepalive off as the
    # live trio. Substitute loopback TCP endpoints for the inter-host links.
    config = (Path(__file__).with_name("Caddyfile").read_text()
              .replace("{$RELEASE_PRIMARY} {$RELEASE_SECONDARY}",
                       "127.0.0.1:19330 127.0.0.1:19331 127.0.0.1:19332")
              .replace("weighted_round_robin 4 1", "weighted_round_robin 7 3 1")
              .replace("health_interval 5s", "health_interval 2s"))
    for name in EDGES:
        edge = nodes[name]
        path = edge.path / "Caddyfile"
        path.write_text(config.replace("{$RELEASE_LISTENER:4333}", str(edge.port)))
        child = launch(stack, "/caddy", "run", "--config", str(path))
        deadline = time.monotonic() + 10
        while True:
            try:
                require(status(edge.port) == version, "unexpected edge version")
                break
            except OSError:
                require(child.poll() is None and time.monotonic() < deadline, "Caddy failed to start")
                time.sleep(0.05)
    return nodes, apps


class TrioRollout(unittest.TestCase):
    def test_two_ingresses_without_auxiliary_then_catch_up(self):
        self.assertEqual({n for _, n in socket.if_nameindex()}, {"lo"})
        with contextlib.ExitStack() as stack:
            nodes, apps = start(stack, Path(stack.enter_context(tempfile.TemporaryDirectory())))
            aux = nodes[AUX]
            old = aux.control()["active"]
            aux.control("withdraw", **{"from": old})
            time.sleep(5)
            pair = {h: nodes[h] for h in EDGES}
            for node in pair.values():
                node.blocked = lambda: aux.control()["withdrawn"]
            traffic = Traffic(pair)
            versions = dict.fromkeys(pair, generation(0)["version"])
            expected = dict.fromkeys(pair, {h: WEIGHTS[h] for h in pair})
            self.assertEqual(traffic.wait(versions), expected)
            for name, node in pair.items():
                port = node.control()["active"]
                dest = {"port": port + 1, "version": apps[port + 1].version}
                self.assertEqual(traffic.switch(name, port, dest, versions, lambda: None), expected)
                self.assertTrue(all(hits[name] == 0 for hits in traffic.withdrawal.values()))
            self.assertTrue(aux.idle())
            aux.control("switch", **{"from": old, "to": old + 1})
            aux.control("restore", **{"from": old + 1})
            time.sleep(3)
            versions[AUX] = apps[old + 1].version
            self.assertEqual(Traffic(nodes).wait(versions), dict.fromkeys(pair, WEIGHTS))

    def test_planned_pause_and_cancel(self):
        self.assertEqual({n for _, n in socket.if_nameindex()}, {"lo"})
        with contextlib.ExitStack() as stack:
            nodes, apps = start(stack, Path(stack.enter_context(tempfile.TemporaryDirectory())))
            versions = dict.fromkeys(nodes, generation(0)["version"])
            full = dict.fromkeys(EDGES, WEIGHTS)
            self.assertEqual(Traffic(nodes).wait(versions), full)
            ports = {name: node.control()["active"] for name, node in nodes.items()}
            for name, node in nodes.items():
                node.control("withdraw", **{"from": ports[name]})
            deadline = time.monotonic() + 15
            while not maintenance_isolated(nodes, ports):
                self.assertLess(time.monotonic(), deadline)
                time.sleep(0.5)
            for name, node in nodes.items():
                self.assertTrue(node.idle())
                node.control("restore", **{"from": ports[name]})
            time.sleep(3)
            self.assertEqual(Traffic(nodes).wait(versions), full)

    def test_rollout_and_rollback(self):
        self.assertEqual({n for _, n in socket.if_nameindex()}, {"lo"}, "use Docker --network none")
        self.assertEqual(subprocess.check_output(["/caddy", "version"], text=True).split()[0], "v2.11.9")
        with contextlib.ExitStack() as stack:
            root = Path(stack.enter_context(tempfile.TemporaryDirectory()))
            nodes, apps = start(stack, root)
            flow = Traffic(nodes, timeout=15)
            versions = dict.fromkeys(nodes, generation(0)["version"])
            full = dict.fromkeys(EDGES, WEIGHTS)
            self.assertEqual(flow.wait(versions), full)
            pool = stack.enter_context(ThreadPoolExecutor(max_workers=1))
            for app in apps.values():
                stack.callback(app.release.set)
            for mode, offset in (("rollout", 1), ("rollback", -1)):
                sse, sockets = streams(stack, nodes)
                for index, (name, node) in enumerate(nodes.items()):
                    source = node.control()["active"]
                    target = {"port": source + offset, "version": apps[source + offset].version}
                    self.assertEqual(len(sse[source]), WEIGHTS[name])
                    self.assertEqual(len(sockets[source]), WEIGHTS[name])
                    if mode == "rollout" and index == 0:
                        # Exhaust the drain budget while both kinds of stream
                        # remain live. Restore admissions without changing ports.
                        with self.assertRaisesRegex(Unsafe, "still draining"):
                            Traffic(nodes, timeout=0).switch(name, source, target, versions, self.fail)
                        before = node.control()
                        self.assertEqual((before["active"], before["withdrawn"]), (source, False))
                        self.assertGreaterEqual(pending(before, source), WEIGHTS[name] * 2)
                        self.assertEqual(flow.wait(versions), full)
                    flow.withdrawal = None
                    switched = pool.submit(flow.switch, name, source, target, versions, lambda: None)
                    deadline = time.monotonic() + 16
                    while flow.withdrawal is None:
                        if switched.done():
                            switched.result()
                            self.fail("switch did not wait for held streams")
                        self.assertLess(time.monotonic(), deadline, "ingress withdrawal timed out")
                        time.sleep(0.02)
                    for edge in EDGES:
                        hits = flow.withdrawal[edge]
                        self.assertEqual(hits[name], 0)
                        self.assertTrue(all(hits[n] > 0 for n in nodes if n != name))
                    route = node.control()
                    self.assertEqual((route["withdrawn"], route["active"]), (True, source))
                    self.assertGreaterEqual(pending(route, source), WEIGHTS[name] * 2)
                    apps[source].release.set()
                    for response in sse[source]:
                        self.assertEqual(response.read(), b"data: 2\n\n")
                    self.assertFalse(switched.done())
                    self.assertGreaterEqual(pending(node.control(), source), WEIGHTS[name])
                    for ws, reader in sockets[source]:
                        send_frame(ws, b"again")
                        self.assertEqual(reader.read(7), b"\x81\x05again")
                        self.assertEqual(reader.read(4), b"\x88\x02\x03\xe8")
                        send_frame(ws, b"\x03\xe8", 0x88)
                        # Complete the WebSocket close handshake on both transport halves.
                        ws.shutdown(socket.SHUT_WR)
                        self.assertEqual(reader.read(1), b"")
                        reader.close()
                        ws.close()
                    self.assertEqual(switched.result(timeout=20), full)
                    self.assertEqual(node.control()["active"], target["port"])
                    self.assertEqual(pending(node.control(), source), 0)
                    self.assertEqual(len(set(versions.values())), 1 if index == len(nodes) - 1 else 2)
                    print(mode, name, "withdrawn", flow.withdrawal, "restored", full, flush=True)
            self.assertEqual(versions, dict.fromkeys(nodes, generation(0)["version"]))


if __name__ == "__main__":
    unittest.main()
