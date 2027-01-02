"""Keep HAProxy closed until the local broker confirms a live, fenced writer."""

import json
import os
import re
import socket
import subprocess
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

from pre_promote import authorize


class Health(BaseHTTPRequestHandler):
    def do_GET(self):
        writer, until = self.server.grant
        active = self.path == "/primary" and writer == self.server.node and time.monotonic() < until
        self.send_response_only(200 if active else 503)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def log_message(self, *args):
        pass


def production_backends(node, addresses):
    # The local HBA accepts loopback and the two peers, never this host's mesh IP.
    expected = {"vps": "10.79.44.1:15432", "vps-contabo": "10.79.44.2:15432"}
    if node not in (*expected, "vps-1") or addresses != expected:
        raise ValueError("unrecognized primary route")
    return {name: "127.0.0.1:15432" if name == node else target for name, target in expected.items()}


def config(backends, port, admin):
    if len(backends) != 2 or len(set(backends.values())) != 2:
        raise ValueError("two distinct database candidates required")
    lines = [f"""global
  maxconn 2048
  stats socket {admin} mode 600 level admin
defaults
  mode tcp
  timeout connect 2s
  timeout client 1h
  timeout server 1h
  timeout check 1s
listen writer
  bind 127.0.0.1:{port}
  option httpchk GET /primary
  http-check expect status 200
  default-server inter 1s fall 2 rise 1 on-marked-down shutdown-sessions"""]
    for index, (name, target) in enumerate(backends.items()):
        if not re.fullmatch("[a-z0-9-]+", name) or not re.fullmatch(r"[a-z0-9.-]+:[0-9]+", target):
            raise ValueError("invalid backend")
        lines.append(f"  server {name} {target} disabled check addr 127.0.0.1 port {25437 + index}")
    return "\n".join(lines) + "\n"


def command(admin, text):
    with socket.socket(socket.AF_UNIX) as client:
        client.settimeout(1)
        client.connect(str(admin))
        client.sendall((text + "\n").encode())
        client.shutdown(socket.SHUT_WR)
        if client.recv(4096).strip():
            raise RuntimeError("HAProxy control rejected")


def serve(scope, node, backends, binary, port, runtime):
    admin = runtime / "admin.sock"
    path = runtime / "writer.cfg"
    path.write_text(config(backends, port, admin))
    servers = {}
    for index, name in enumerate(backends):
        server = HTTPServer(("127.0.0.1", 25437 + index), Health)
        server.node = name
        server.grant = (None, 0)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        servers[name] = server
    admin.unlink(missing_ok=True)
    proxy = subprocess.Popen([binary, "-db", "-f", str(path)])
    previous = None
    try:
        while proxy.poll() is None:
            start = time.monotonic()
            writer = None
            try:
                for name in backends:
                    if authorize(scope, node, "route", target=name):
                        writer = name
                        break
            except (OSError, ValueError):
                pass
            if time.monotonic() >= start + 3 or not admin.exists():
                writer = None
            if previous and previous != writer:
                servers[previous].grant = (None, 0)
                command(admin, "disable server writer/" + previous)
                command(admin, "shutdown sessions server writer/" + previous)
            if writer:
                servers[writer].grant = (writer, start + 4)
                if previous != writer:
                    command(admin, "enable server writer/" + writer)
            previous = writer
            time.sleep(1)
    finally:
        if proxy.poll() is None:
            proxy.terminate()
        proxy.wait()
    raise RuntimeError("HAProxy exited")


if __name__ == "__main__":
    cfg = json.loads((Path(os.environ["CREDENTIALS_DIRECTORY"]) / "route.json").read_bytes())
    if cfg["scope"] != "xz":
        sys.exit("unexpected production scope")
    targets = production_backends(cfg["node"], cfg["backends"])
    serve(cfg["scope"], cfg["node"], targets, "/opt/xz-ha/haproxy", 25435, Path("/run/xz-writer"))
