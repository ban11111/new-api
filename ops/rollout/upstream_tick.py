"""Invoke only the serving primary through its private admission socket."""
import json
from pathlib import Path

from controller import require, target
from node import SOCKET, identity
from traffic import LocalSocket, control


def main():
    state = json.loads(Path("/var/lib/xingzhi-release/journal.json").read_text())
    item = target(state["live"], 0)
    route = control(SOCKET)
    if state["running"] or route["withdrawn"]:
        print("Release in progress, retry on next timer")
        return
    require(not item.get("baseline") and route["active"] == item["port"], "unexpected primary")
    info = identity(item)
    pid = info["State"]["Pid"]
    require(pid > 1 and info["State"]["Running"], "inactive worker")
    conn = LocalSocket(f"/proc/{pid}/root/run/generation/admission.sock")
    conn.timeout = 300
    try:
        conn.connect()
        # Pin this connection before rechecking. Retirement either wins
        # admission or waits for the synchronous scheduled job to finish.
        route = control(SOCKET)
        require(not route["withdrawn"] and route["active"] == item["port"], "primary changed")
        conn.request("POST", "/upstream")
        require(conn.getresponse().status == 204, "upstream schedule failed")
        print("Schedule checked", item["version"], item["port"])
    finally:
        conn.close()


if __name__ == "__main__":
    main()
