"""Restricted node RPC. The forced command holds the gateway flock for this session."""
import json
import os
import re
import sys
import traceback
from pathlib import Path

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

import trio_stage as stage
import trio_traffic as ingress
from controller import require
from traffic import Throttled, Unhealthy, control
from trio_manifest import HOSTS, MAIN, ROOT, ROUTERS, approved, target, trusted


class Agent:
    def __init__(self, name):
        self.name = name
        self.socket = ROUTERS[name]
        self.checked = {}
        self.failed = set()
        self.plans = {}

    def route(self, action, args):
        if action == "status":
            require(not args, "unexpected arguments")
            return control(self.socket)
        if action == "probe":
            require(set(args) == {"tag"} and re.fullmatch("[0-9a-f]{32}", args["tag"]), "invalid tag")
            return control(self.socket, "probe", **args)
        require(action in ("withdraw", "switch", "restore"), "unexpected action")
        require(set(args) == ({"from", "to"} if action == "switch" else {"from"}), "unexpected arguments")
        source = args["from"]
        route = control(self.socket)
        require(source == route["active"] and type(source) is int, "route moved")
        # Only permit operations on generations checked in this same locked
        # session. A compromised launcher cannot switch to arbitrary services.
        require(source in self.checked, "unverified source")
        if action == "restore":
            stage.check(self.name, target(approved(self.checked[source]), self.name))
        if action == "switch":
            dest = args["to"]
            require(type(dest) is int and dest != source and dest in self.checked and dest not in self.failed, "unverified port")
            require(route["withdrawn"] and ingress.idle(self.name), "generation still in use")
            require(not route["requests"].get(str(source)), "in-flight generation")
            record = approved(self.checked[dest])
            stage.check(self.name, target(record, self.name))
        return control(self.socket, action, **args)

    def handle(self, req):
        op = req["op"]
        if op in ("config_reserve","config_approve","config_create"):
            from trio_console import prepare_node
            return prepare_node(self.name,req)
        if op == "job_rotation":
            import trio_handoff
            return trio_handoff.operate(self, req)
        if op == "console_write":
            import trio_console
            return trio_console.writer_command(self.name, req)
        if op == "worker_trial":
            from trio_job_probe import trial
            live = control(self.socket)
            require(self.name in MAIN and not live["withdrawn"] and self.checked.get(live["active"]) == req["id"],
                    "verified live approval required")
            return trial(self.name, req["id"], req["template"])
        if op == "catalog_approval":
            return "catalog_sha256" in approved(req["id"])
        if op == "catalog_install":
            import trio_catalog
            return trio_catalog.install(self.name, approved(req["id"]), req["role"], req["payload"])
        if op == "network":
            import trio_network
            try:
                return trio_network.report()
            except (OSError, ValueError):
                return {}
        if op == "spare":
            import trio_offline
            require(self.name == trio_offline.AUX and req["id"] in self.checked.values(), "unchecked slot owner")
            return trio_offline.spare(approved(req["id"]))
        if op == "catchup":
            import trio_offline
            require(self.name == trio_offline.AUX and req["base"] in self.checked.values(), "unchecked source")
            return trio_offline.receive(req)
        if op == "control":
            return self.route(req["action"], req["params"])
        if op == "idle":
            return ingress.idle(self.name)
        if op == "maintenance_admission":
            item = target(approved(req["id"]), self.name)
            require(self.checked.get(item["port"]) == req["id"], "unchecked live build")
            return stage.maintenance_admission(self.name, item, req["operation"], req["session"])
        if op == "maintenance_probe":
            state = control(self.socket)
            require(self.name in MAIN and state["withdrawn"] is True
                    and state["active"] in self.checked and state["probe"] == [req["tag"], 0],
                    "unverified withdrawal")
            with ingress.ingress(self.name):
                return ingress.maintenance_probe(3333, req["tag"])
        if op == "probe":
            require(self.name in MAIN and re.fullmatch("[0-9a-f]{32}", req["tag"])
                    and type(req["count"]) is int and req["count"] in (10, 11), "invalid probe")
            return ingress.probe(self.name, req["tag"], req["count"])
        if op in ("blocked", "fence"):
            require(self.name in MAIN, "not an ingress")
            if op == "fence":
                require(type(req["blocked"]) is bool, "bad auxiliary fence")
                ingress.fence(self.name, req["blocked"])
            return ingress.blocked(self.name)
        if op in ("ha_jobs", "ha_watermark"):
            require(self.name in MAIN and set(req) == {"op", "id"}, "invalid HA inspection")
            release = approved(req["id"])
            if op == "ha_jobs":
                from trio_pair import service_proof
                return service_proof(self.name, release)
            import trio_snapshot
            require(self.name == MAIN[0] and stage.database_writer(self.name) == self.name,
                    "wrong watermark source")
            return trio_snapshot.writer(reverse=True)
        if op == "snapshot":
            require(self.name == MAIN[0] and set(req) == {"op", "id", "proof", "drill"}
                    and type(req["drill"]) is bool and type(req["proof"]) is dict,
                    "invalid snapshot request")
            release = approved(req["id"])
            if req["drill"]:
                live = control(self.socket)
                require(not live["withdrawn"] and self.checked.get(live["active"]) == req["id"],
                        "drill requires the verified active generation")
            else:
                require(release["mandatory"] is True, "migration approval required")
            import trio_snapshot
            return trio_snapshot.snapshot(release, req["proof"], drill=req["drill"])
        if op in ("plan", "prune", "retire_baseline"):
            item = target(approved(req["id"]), self.name)
            require(isinstance(req["keep"], list) and 1 <= len(req["keep"]) <= 5, "invalid keep set")
            keep = [approved(k) for k in req["keep"]]
            if op == "retire_baseline":
                standby, = keep
                return stage.retire_baseline(self.name, item, target(standby, self.name))
            import trio_retention
            session = (req["id"], tuple(req["keep"]))
            plan = trio_retention.plan(self.name, item, keep)
            if op == "plan":
                self.plans[session] = plan
                return plan
            require(plan and self.plans.pop(session, None) == plan, "unconfirmed cleanup plan")
            return trio_retention.prune(self.name, item, keep)
        require(op in ("sample", "archive", "warm", "check", "publish", "retire", "park", "confirm_failed"), "unknown action")
        item = target(approved(req["id"]), self.name)
        if op in ("sample", "archive"):
            return getattr(stage, op)(self.name, item)
        if op in ("retire", "park"):
            route = control(self.socket)
            require(route["active"] != item["port"] and not route["withdrawn"], "cannot retire serving Web")
            require(not route["requests"].get(str(item["port"])), "generation still in use")
            return getattr(stage, op)(self.name, item)
        if op == "publish":
            require(self.checked.get(item["port"]) == req["id"], "unchecked asset owner")
        result = getattr(stage, op)(self.name, item)
        require(result is not False, "node operation incomplete")
        if op in ("check", "confirm_failed"):
            if op == "confirm_failed":
                require(result is True, "unconfirmed failure")
                self.failed.add(item["port"])
            self.checked[item["port"]] = req["id"]
        if op == "check" and req.get("config"):
            return stage.CONFIG_CHECK
        return True


def main():
    os.umask(0o077)
    require(__debug__ and os.geteuid() == 0, "root with checks enabled required")
    trusted(ROOT, directory=True)
    name = trusted(ROOT / "host").read_text().strip()
    require(name in HOSTS, "unknown node")
    if name != "vps":
        require(os.environ.get("SSH_ORIGINAL_COMMAND") == "node-trio", "not the release command")
    agent = Agent(name)
    print(json.dumps(dict(locked=True, name=name)), flush=True)
    while line := sys.stdin.buffer.readline(65537):
        require(len(line) <= 65536 and line.endswith(b"\n"), "oversized command")
        try:
            out = {"result": agent.handle(json.loads(line))}
        except Throttled:
            out = {"throttled": True}
        except Unhealthy:
            out = {"unhealthy": True}
        except Exception as exc:
            frame = traceback.extract_tb(exc.__traceback__)[-1]
            out = {"fault": type(exc).__name__, "at": [frame.name, frame.lineno]}
        print(json.dumps(out), flush=True)


if __name__ == "__main__":
    main()
