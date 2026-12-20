"""Run with unshare -n in a disposable Linux network namespace, never on the host."""

import contextlib
import http.client
import http.server
import os
import socket
import subprocess
import threading


class Origin(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def do_GET(self):
        data = str(self.server.server_port).encode()
        if self.path == "/events":
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(b"data: " + data + b"\n\n")
            self.wfile.flush()
            if self.server.finish.wait(10):
                self.wfile.write(b"data: done\n\n")
            self.close_connection = True
        elif self.path == "/ws":
            self.send_response(101)
            self.send_header("Upgrade", "websocket")
            self.send_header("Connection", "Upgrade")
            self.send_header("Sec-WebSocket-Accept", "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=")
            self.end_headers()
            if self.rfile.read(7) == b"\x81\x81abcd!":
                self.wfile.write(b"\x81\x01A")
            self.close_connection = True
        else:
            self.send_response(200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)


def verify():
    if os.stat("/proc/self/ns/net") == os.stat(
        "/proc/1/ns/net"
    ) or socket.if_nameindex() != [(1, "lo")]:
        raise RuntimeError("isolated network required")
    subprocess.run(["ip", "link", "set", "lo", "up"], check=True)
    with contextlib.ExitStack() as stack:
        for port in (3333, 4333, 8723):
            server = stack.enter_context(
                http.server.ThreadingHTTPServer(("127.0.0.1", port), Origin)
            )
            server.finish = threading.Event()
            threading.Thread(target=server.serve_forever, daemon=True).start()
            stack.callback(server.shutdown)
            stack.callback(server.finish.set)
            if port == 3333:
                old = server

        def connect(port=3333):
            return stack.enter_context(
                contextlib.closing(
                    http.client.HTTPConnection("127.0.0.1", port, timeout=4)
                )
            )

        def read(connection):
            connection.request("GET", "/")
            return connection.getresponse().read()

        persistent = connect()
        assert read(persistent) == b"3333"
        stream = connect()
        stream.request("GET", "/events")
        events = stream.getresponse()
        assert events.readline() == b"data: 3333\n"
        ws = connect()
        ws.request(
            "GET",
            "/ws",
            headers={
                "Connection": "Upgrade",
                "Upgrade": "websocket",
                "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
                "Sec-WebSocket-Version": "13",
            },
        )
        response = ws.getresponse()
        assert response.status == 101
        subprocess.run(["nft", "-f", "-"], input=RULE, text=True, check=True)
        assert all(read(connect()) == b"4333" for _ in range(20))
        assert read(connect(8723)) == b"8723"
        assert read(persistent) == b"3333"
        fresh = connect()
        assert read(fresh) == b"4333"
        subprocess.run(
            ["nft", "-f", "-"],
            input="delete element ip xz_transition ports { 3333 }\n",
            text=True,
            check=True,
        )
        assert read(fresh) == b"4333" and read(connect()) == b"3333"
        ws.sock.sendall(b"\x81\x81abcd!")
        assert ws.sock.recv(3, socket.MSG_WAITALL) == b"\x81\x01A"
        old.finish.set()
        assert events.read() == b"\ndata: done\n\n"
        print("new TCP, retained keepalive, SSE, WebSocket, FDE and reversal verified")


RULE = """table ip xz_transition {
 set ports { type inet_service; elements = { 3333 }; }
 chain output {
  type nat hook output priority -110; policy accept;
  oifname "lo" ip saddr 127.0.0.1 ip daddr 127.0.0.1 tcp dport @ports tcp flags & (syn|ack) == syn ct state new counter redirect to :4333
 }
}
"""

if __name__ == "__main__":
    verify()
