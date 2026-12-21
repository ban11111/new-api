"""Observe the other gateway over WireGuard. Never change routing or releases."""

import datetime
import http.client
import json
import os
import socket
import sys
import time
from pathlib import Path

# Installed alongside the shared Telegram sender, including under python -I.
sys.path.insert(0, str(Path(__file__).resolve().parent))
from release_alert import notify

PEERS = {
    "vps-1": ("vps", "10.79.43.2", 14335),
    "vps": ("vps-1", "10.79.43.1", 14334),
}
LABELS = {
    "unreachable": "🔴 对端不可达",
    "gateway": "🟠 网关异常，主机仍可达",
    "ok": "🟢 网关已恢复",
}


def probe(address, port):
    conn = http.client.HTTPConnection(address, port, timeout=3)
    try:
        conn.request("GET", "/api/status", headers={"Host": "starlace-ai.com"})
        response = conn.getresponse()
        if response.status == 200 and json.loads(response.read(1048576))["data"]["setup"] is True:
            return "ok"
        return "gateway"
    except (ValueError, KeyError, TypeError):
        return "gateway"
    except (OSError, http.client.HTTPException):
        pass
    finally:
        conn.close()
    # A greeting is enough to establish reachability. No SSH login or key.
    try:
        with socket.create_connection((address, 22), timeout=3) as sock:
            with sock.makefile("rb") as stream:
                if stream.readline(256).startswith(b"SSH-"):
                    return "gateway"
    except OSError:
        pass
    return "unreachable"


def observe(record, credentials, local, result, now, test=False):
    peer = PEERS[local][0]
    zone = datetime.timezone(datetime.timedelta(hours=8))
    stamp = datetime.datetime.fromtimestamp(now, zone).strftime("%Y-%m-%d %H:%M:%S")
    prefix = f"星织互检 · {local} → {peer}"
    if test:
        if result != "ok":
            raise RuntimeError("peer probe failed")
        notify(credentials, f"{prefix}\n互检和独立发信测试通过（无需处理）\n北京时间 {stamp}")
        return
    old = json.loads(record.read_text()) if record.exists() else {}
    failures = 0 if result == "ok" else min(3, old.get("failures", 0) + 1)
    successes = 0 if result != "ok" else min(2, old.get("successes", 0) + 1)
    unreachable = min(3, old.get("unreachable", 0) + 1) if result == "unreachable" else 0
    sent = old.get("sent", "ok")
    at = old.get("at", 0)
    # Alternating timeout and HTTP errors still count as consecutive failures.
    alarm = failures == 3 and (sent == "ok" or now - at >= 1800)
    escalation = sent == "gateway" and unreachable == 3
    recovery = successes == 2 and sent != "ok"
    if alarm or escalation or recovery:
        detail = {
            "unreachable": "网关和 SSH 均无有效响应，请检查主机与 WireGuard",
            "gateway": "请检查对端网关进程及 /api/status",
            "ok": "连续 2 次探测通过，无需处理",
        }[result]
        if result != "ok":
            detail = "连续 3 次网关探测失败\n" + detail
        notify(credentials, f"{LABELS[result]} · {peer}\n{detail}\n探测端 {local} · 北京时间 {stamp}")
        sent, at = result, now
    new = dict(failures=failures, successes=successes, unreachable=unreachable, sent=sent, at=at)
    if old != new:
        tmp = record.with_suffix(".tmp")
        tmp.write_text(json.dumps(new))
        tmp.replace(record)


if __name__ == "__main__":
    try:
        local = sys.argv[1]
        peer, address, port = PEERS[local]
        result = probe(address, port)
        observe(Path(os.environ["STATE_DIRECTORY"]) / "peer.json",
                Path(os.environ["CREDENTIALS_DIRECTORY"]), local, result,
                int(time.time()), sys.argv[2:] == ["--test"])
        print(local, peer, result)
    except Exception as error:
        sys.exit("Peer check failed: " + type(error).__name__)
