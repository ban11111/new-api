"""Independent observations, with no permission to switch a router."""
import concurrent.futures
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import require
from trio_manifest import AUX, HOSTS, MAIN, MESH, ROOT, trusted

GAP = 22
STABLE = 300
SAMPLES = 3


def write(path, data):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False, mode="w") as out:
        json.dump(data, out, separators=(",", ":"))
        out.flush()
        os.fsync(out.fileno())
    os.replace(out.name, path)


def fields(kind):
    # Never persist peer keys or public addresses.
    lines = subprocess.check_output(["wg", "show", "wg-xzha", kind], text=True, timeout=2)
    return dict(row.split("\t", 1) for row in lines.splitlines())


def probe(ip):
    result = subprocess.run(["ping", "-4", "-n", "-c3", "-i0.25", "-W1", ip],
                            capture_output=True, text=True, timeout=4, env={"LC_ALL": "C", "PATH": "/usr/bin:/bin"})
    counts = re.search(r"3 packets transmitted, (\d+) received", result.stdout)
    require(result.returncode in (0, 1) and counts and int(counts[1]) <= 3, "ping failed locally")
    received = int(counts[1])
    rtt = re.search(r"= [\d.]+/([\d.]+)/", result.stdout)
    require(not received or rtt, "missing latency")
    return {"lost": 3 - received, "ms": float(rtt[1]) if rtt else None}


def counters():
    stats = Path("/sys/class/net/eth0/statistics")
    data = {n: int((stats / n).read_text()) for n in ("rx_packets", "tx_packets", "rx_dropped", "tx_dropped")}
    rows = [line.split() for line in Path("/proc/net/snmp").read_text().splitlines() if line.startswith("Tcp:")]
    data["retrans"] = int(rows[1][rows[0].index("RetransSegs")])
    return data


def measure(name):
    peers = {ip: peer for peer, ip in fields("allowed-ips").items()}
    endpoints, handshakes = fields("endpoints"), fields("latest-handshakes")
    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        work = {}
        for other in HOSTS:
            if name == other:
                continue
            key = peers[MESH[other] + "/32"]
            address = ipaddress.IPv4Address(endpoints[key].rsplit(":", 1)[0])
            require(address.is_global, "unexpected mesh endpoint")
            work[other] = (pool.submit(probe, MESH[other]), pool.submit(probe, str(address)), int(handshakes[key]))
        return {host: dict(mesh=a.result(), public=b.result(), handshake=int(time.time()) - stamp)
                for host, (a, b, stamp) in work.items()}


def advance(previous, name, links, counts, now, mono, boot):
    elapsed = mono - previous.get("mono", mono)
    continuous = (previous.get("boot") == boot and 8 <= elapsed <= GAP
                  and abs(now - previous["at"] - elapsed) <= 2)
    old = previous if continuous else {}
    rates = {k: round(max(0, v - old["counts"][k]) / elapsed, 2) for k, v in counts.items()} if old else {}
    warnings = []
    for peer, row in links.items():
        prior = old.get("links", {}).get(peer, {})
        for kind in ("mesh", "public"):
            p = row[kind]
            bad = p["lost"] or p["ms"] > 150 or (kind == "mesh" and not 0 <= row["handshake"] <= 180)
            p["bad"] = prior.get(kind, {}).get("bad", 0) + 1 if bad else 0
            if p["bad"] >= SAMPLES:
                warnings.append(peer + "/" + kind)
    spike = old.get("spike", 0) + 1 if rates.get("rx_packets", 0) > 1000 else 0
    if spike >= SAMPLES:
        warnings.append("rx")
    if rates.get("retrans", 0) > 10:
        warnings.append("retrans")
    main_ok = all(not links[h]["mesh"]["bad"] for h in MAIN if h != name)
    lost = main_ok and name in MAIN and links[AUX]["mesh"]["lost"] == 3
    down = old.get("down", 0) + 1 if lost else 0
    good = main_ok and all(not v["mesh"]["bad"] for v in links.values())
    since = old.get("since") if good else None
    if good and since is None:
        since = mono
    recent = {k: t for k, t in old.get("recent", {}).items() if 0 <= now - t < 180}
    recent.update(dict.fromkeys(warnings, now))
    return dict(host=name, at=now, recent=recent, mono=mono, boot=boot, links=links, counts=counts, rates=rates,
                spike=spike, warnings=warnings, down=down, since=since,
                healthy=int(mono - since) if good else 0)


def fresh(data, host, now=None):
    now = time.time() if now is None else now
    return data.get("host") == host and -2 <= now - data["at"] <= GAP


def report(root=ROOT):
    return json.loads(trusted(root / "network.json").read_bytes())


def main():
    os.umask(0o077)
    name = trusted(ROOT / "host").read_text().strip()
    require(name in HOSTS, "unknown host")
    path = ROOT / "network.json"
    old = report() if path.exists() else {}
    links = measure(name)
    now = int(time.time())
    row = advance(old, name, links, counters(), now, time.monotonic(),
                  Path("/proc/sys/kernel/random/boot_id").read_text().strip())
    write(path, row)
    # Hourly buckets preserve the lead-up and aftermath even through an outage.
    history = ROOT / "network-history"
    history.mkdir(exist_ok=True, mode=0o700)
    trusted(history, directory=True)
    with (history / str(now // 3600)).open("a") as out:
        out.write(json.dumps(row, separators=(",", ":")) + "\n")
    if old.get("at", 0) // 3600 != now // 3600:
        for entry in history.iterdir():
            if entry.name.isdecimal() and int(entry.name) < now // 3600 - 168:
                trusted(entry).unlink()
    if name == MAIN[1] and (ROOT / "network.enabled").exists():
        state = json.loads(trusted(ROOT / "journal.json").read_bytes())
        if not state["frozen"] and not state["running"] and (
                row["down"] >= SAMPLES and not state["behind"]
                or state.get("auto_aux") and row["healthy"] >= STABLE):
            subprocess.run(["systemctl", "start", "--no-block", "xingzhi-network-action.service"],
                           check=True, timeout=4)


def outage(nodes):
    rows = {name: nodes[name].call("network") for name in MAIN}
    return all(fresh(row, name) and row["down"] >= SAMPLES for name, row in rows.items())


def ready(nodes):
    rows = {name: nodes[name].call("network") for name in HOSTS}
    return all(fresh(row, name) and row["healthy"] >= STABLE for name, row in rows.items())


if __name__ == "__main__":
    main()
