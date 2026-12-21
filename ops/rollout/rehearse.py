"""Isolated two-entry integration test. Run only in the networkless test image."""

import contextlib
import functools
import hashlib
import http.client
import http.server
import json
import pathlib
import subprocess
import tempfile
import threading
import time
import unittest

from node import publish
from traffic import PROBES, Traffic, control, status

from controller import Controller, Journal


class Backend(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        if self.server.failing:
            self.send_error(503)
            return
        self.send_response(200)
        if self.path.startswith("/static/"):
            self.end_headers()
            self.wfile.write(self.server.version.encode())
            return
        if self.path == "/stream":
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            self.wfile.write(b"data: 1\n\n")
            self.wfile.flush()
            if self.server.release.wait(200):
                self.wfile.write(b"data: 2\n\n")
            return
        self.end_headers()
        self.wfile.write(
            json.dumps(
                {"data": {"setup": True, "version": self.server.version}},
                separators=(",", ":"),
            ).encode()
        )


class Node:
    def __init__(self, index, root):
        self.port = 13330 + index
        self.path = root / str(index)
        self.path.mkdir(mode=0o700)
        self.control = functools.partial(control, str(self.path / "control.sock"))

    def probe(self, tag):
        return [status(self.port, tag) for _ in range(PROBES)]

    def retire(self, item):
        return not self.control()["requests"].get(str(item["port"]), 0)

    def publish(self, item):
        publish(item, self.path)

    def warm(self, item):
        self.check(item)

    def check(self, target):
        if status(target["port"]) != target["version"]:
            raise AssertionError("wrong backend")


def launch(stack, *args):
    process = subprocess.Popen(args, stdout=subprocess.DEVNULL)
    stack.callback(process.wait, timeout=10)
    stack.callback(process.terminate)
    return process


def generation(n):
    sha = str(n) * 40
    return {
        "sha": sha,
        "compatible": [str(i) * 40 for i in range(n)],
        "digest": str(n) * 64,
        "version": "v1.0.0-20261221-" + sha[:8],
        "assets": {
            f"/static/index.{n}.js": hashlib.sha256(
                ("v1.0.0-20261221-" + sha[:8]).encode()
            ).hexdigest()
        },
        "ports": [21000 + n, 21010 + n],
    }


class Lab:
    def __init__(self, nodes):
        self.nodes = nodes
        self.notifications = []
        self.ready = True

    def alert(self, event, state):
        self.notifications.append(event)

    def guard(self, release, latest=False):
        if release not in [generation(i) for i in range(3)]:
            raise AssertionError("unauthorized release")

    def available(self, release):
        return self.ready


class Migration(unittest.TestCase):
    def test_both_edges(self):
        with contextlib.ExitStack() as stack:
            root = pathlib.Path(stack.enter_context(tempfile.TemporaryDirectory()))
            nodes = [Node(i, root) for i in range(2)]
            release = threading.Event()
            apps = {}
            for i, node in enumerate(nodes):
                for n in range(3):
                    port = 21000 + 10 * i + n
                    app = http.server.ThreadingHTTPServer(("127.0.0.1", port), Backend)
                    app.version = "v1.0.0-20261221-" + str(n) * 8
                    app.failing = False
                    apps[port] = app
                    app.release = release
                    stack.callback(app.server_close)
                    stack.callback(app.shutdown)
                    threading.Thread(target=app.serve_forever, daemon=True).start()
                launch(
                    stack,
                    "/router",
                    "-listen",
                    f"127.0.0.1:{19330 + i}",
                    "-initial",
                    str(21000 + 10 * i),
                    "-state",
                    str(node.path),
                )
            for node in nodes:
                config = node.path / "Caddyfile"
                template = pathlib.Path(__file__).with_name("Caddyfile").read_text()
                config.write_text(
                    template.replace("{$RELEASE_LISTENER:4333}", str(node.port))
                    .replace("{$RELEASE_PRIMARY}", "127.0.0.1:19330")
                    .replace("{$RELEASE_SECONDARY}", "127.0.0.1:19331")
                )
                proc = launch(stack, "/caddy", "run", "--config", str(config))
                deadline = time.monotonic() + 10
                while proc.poll() is None and time.monotonic() < deadline:
                    try:
                        if status(node.port) == generation(0)["version"]:
                            break
                    except OSError:
                        time.sleep(0.05)
                else:
                    self.fail("entry failed startup")
            traffic = Traffic(nodes)
            versions = [generation(0)["version"]] * 2
            traffic.wait(versions)
            streams = []
            for node in nodes:
                for _ in range(5):
                    conn = http.client.HTTPConnection(
                        "127.0.0.1", node.port, timeout=200
                    )
                    stack.callback(conn.close)
                    conn.request("GET", "/stream", headers={"Host": "starlace-ai.com"})
                    stream = conn.getresponse()
                    stack.callback(stream.close)
                    self.assertEqual(stream.readline(), b"data: 1\n")
                    streams.append(stream)
            stack.callback(release.set)
            journal = Journal(root)
            journal.initialize(generation(0))
            fleet = Lab(nodes)
            for n in (1, 2):
                journal.enqueue(generation(n), lambda a, b: a < b)
                Controller(journal, fleet).tick()
                self.assertEqual(journal.read()["live"], generation(n))
                for i, node in enumerate(nodes):
                    self.assertGreater(
                        node.control()["requests"][str(21000 + 10 * i)], 0
                    )
                print("both entries verified generation", n, flush=True)
            apps[21002].failing = True
            Controller(journal, fleet).tick()
            self.assertEqual(journal.read()["live"], generation(1))
            self.assertTrue(journal.read()["frozen"])
            self.assertEqual(
                fleet.notifications, ["health failure", "rollback verified"]
            )
            for node in nodes:
                for n in (1, 2):
                    with contextlib.closing(
                        http.client.HTTPConnection("127.0.0.1", node.port, timeout=5)
                    ) as conn:
                        conn.request(
                            "GET",
                            f"/static/index.{n}.js",
                            headers={"Host": "starlace-ai.com"},
                        )
                        self.assertEqual(
                            conn.getresponse().read().decode(), generation(n)["version"]
                        )
            release.set()
            for stream in streams:
                self.assertEqual(stream.read(), b"\ndata: 2\n\n")


if __name__ == "__main__":
    unittest.main()
