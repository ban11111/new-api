"""Fresh pre-adoption recovery point for the unchanged live application only."""
import os
from pathlib import Path
import re
import sys

sys.path[:0] = ["/opt/xz-ha", "/opt/xingzhi/rollout-trio"]
from controller import require
import trio_jobs as jobs
from trio_fleet import Fleet
from trio_manifest import ROOT, HOSTS, MAIN, trusted, key
from trio_release import Controller
import trio_snapshot


PROGRAMS = ("cutover_checkpoint.py", "cutover_node.py", "cutover_jobs.py", "cutover_reverse.py",
            "reverse_stream.py", "cutover_pg.py", "cutover_join.py", "controlled_start.py", "broker.py")


def idle(state, live, frozen):
    require(key(state["live"]) == live == state["rollback_verified"]
            and state["live"]["mandatory"] is True and state["frozen"] is frozen
            and not any(state.get(k) for k in ("pending", "running", "trial", "retired", "offline",
                                              "behind", "interrupted", "auto_aux")), "unsafe queue")


def operations(fleet, item, tip):
    require(re.fullmatch("[0-9a-f]{40}", tip), "invalid operations revision")
    fleet.guard(item)
    require(fleet.git("rev-parse", "refs/remotes/origin/main^{commit}") == tip,
            "operations revision changed")
    changes = fleet.git("diff", "--no-renames", "--name-only", item["sha"], tip, "--").splitlines()
    require(all(path.startswith("ops/ha/") for path in changes), "application or rollout code changed")
    for name in PROGRAMS:
        path = Path("/opt/xz-ha") / name
        require(not path.is_symlink() and path.stat().st_uid == 0 and not path.stat().st_mode & 0o022
                and fleet.git("hash-object", str(path)) == fleet.git("rev-parse", tip + ":ops/ha/" + name),
                "unverified operations program")


def confirm(state, live, tip, session):
    idle(state, live, True)
    intent = state["snapshot_intents"][live]
    receipt = state["snapshot_receipts"][intent["nonce"]]
    require(state["ha_checkpoint"] == dict(session=session, live=live, tip=tip, nonce=intent["nonce"])
            and trio_snapshot.confirm(state["live"], intent, receipt, drill=False) is True,
            "wrong maintenance checkpoint")
    return receipt


def checkpoint(live, tip, session):
    require(os.geteuid() == 0 and __debug__ and re.fullmatch("[a-f0-9]{32}", session)
            and trusted(ROOT / "host").read_text().strip() == "vps", "not the coordinator")
    os.umask(0o077)
    ctl = Controller(ROOT, Fleet(), jobs)
    with ctl.journal.lock():
        state = ctl.state = ctl.journal.read()
        idle(state, live, True)
        item = state["live"]
        operations(ctl.fleet, item, tip)
        with ctl.fleet.locks(HOSTS) as nodes:
            require(all(nodes[n].blocked() is False for n in MAIN), "isolated auxiliary")
            ctl.verify(item, nodes)
            receipt = ctl.backup(item, nodes)
            operations(ctl.fleet, item, tip)
            state["ha_checkpoint"] = dict(session=session, live=live, tip=tip, nonce=receipt["proof"]["nonce"])
            confirm(state, live, tip, session)
            ctl.save("HA pre-adoption checkpoint " + tip + " " + receipt["sha256"])
            print("verified", receipt["number"], receipt["sha256"])


if __name__ == "__main__":
    checkpoint(*sys.argv[1:])
