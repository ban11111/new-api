"""Single writer on the old VPS for the two live ingresses and three Web routers."""
import argparse
import json
import os
import re
import subprocess
import sys
import tempfile
import time
from pathlib import Path

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

import trio_network as network
import trio_handoff as handoff
import trio_offline
from controller import Journal, require
from traffic import Throttled, Unhealthy, Unsafe
from release import LockBusy
from trio_fleet import Fleet, UnconfirmedLock
from trio_manifest import AUX, HOSTS, MAIN, ROOT, approved, key, target, trusted, validate
from trio_traffic import Traffic, WeightSkew


SKEW_LIMIT = 3
DEFERRED = object()


def publish_success(root, sha):
    require(re.fullmatch("[a-f0-9]{40}", sha), "invalid healthy revision")
    with tempfile.NamedTemporaryFile(mode="w", dir=root, delete=False) as tmp:
        tmp.write(f"{int(time.time())} {sha}\n")
        tmp.flush()
        os.fsync(tmp.fileno())
    os.replace(tmp.name, root / "last-ok")
    fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def migration_snapshot(controller, item, nodes, *, drill=False):
    """The coordinator and its synchronous backup host independently verify the same request."""
    import trio_snapshot

    require(drill or item["mandatory"] is True, "migration approval required")
    state = controller.state
    identifier = key(item)
    read = None
    if os.path.lexists("/etc/xz-ha/route.json"):
        import trio_stage
        if trio_stage.database_writer(MAIN[1]) == MAIN[0]:
            def read():
                require(trio_stage.database_writer(MAIN[1]) == MAIN[0], "writer moved")
                return nodes[MAIN[0]].call("ha_watermark", id=identifier)
    previous = state.get("snapshot_intents", {}).get(identifier)
    if not drill and previous and 0 <= time.time() - previous["at"] <= 120:
        proof = previous
    else:
        proof = trio_snapshot.watermark(read) if read else trio_snapshot.watermark()
    if not drill:
        state.setdefault("snapshot_intents", {})[identifier] = proof
        controller.save("mandatory snapshot intent " + item["sha"])
    if read:
        trio_snapshot.validate_proof(proof, lifetime=trio_snapshot.MAX_AGE)
        started, _ = trio_snapshot.standby(proof, coordinator=True, wait=12)
    receipt = nodes[MAIN[0]].snapshot(item, proof, drill=drill)
    if read:
        end, position = trio_snapshot.standby(proof, coordinator=True)
        require(started == end and trio_snapshot.lsn(position) >= trio_snapshot.lsn(receipt["replay"]),
                "coordinator replay changed")
    require(trio_snapshot.confirm(item, proof, receipt, drill=drill, **({"read": read} if read else {})) is True,
            "unverified backup peer")
    require(receipt["drill"] is drill and receipt["proof"] == proof and receipt["release"] == identifier
            and receipt["sha"] == item["sha"] and re.fullmatch("[0-9a-f]{64}", receipt["sha256"]),
            "snapshot not bound to release")
    if not drill:
        history = state.setdefault("snapshot_receipts", {})
        require(history.setdefault(proof["nonce"], receipt) == receipt, "snapshot changed on retry")
        state.setdefault("snapshots", {})[item["sha"]] = receipt["sha256"]
        controller.save("mandatory snapshot verified " + item["sha"])
    return receipt


def shared_config(a,b):
    return (a.get("config_parent") or b.get("config_parent")) and a["image"] == b["image"] and a["sha"] == b["sha"]


def distinct(source, dest):
    for name in HOSTS:
        for field in ("ports", "ips", "containers"):
            require(source[field][name] != dest[field][name], "generation identity reused")


class Controller:
    def __init__(self, root, fleet, services, traffic=Traffic):
        self.journal = Journal(root)
        self.fleet = fleet
        self.services = services
        self.traffic = traffic

    def save(self, event):
        self.journal.write(self.state, event)
        print(event, flush=True)

    def capacity_ready(self, nodes, item, operation):
        failures = self.fleet.shortages(nodes, item)
        if not failures:
            return True
        s = self.state
        wait = {"forward": "waiting for capacity", "standby": "waiting for rollback capacity"}.get(operation)
        # Other operations freeze on failure. Link their sample to the ensuing freeze event.
        repeat = wait and s["events"][-1][1] == wait
        sample = dict(at=int(time.time()), event=len(s["events"]) - (1 if repeat else 0),
                      operation=operation, sha=item["sha"], shortages=failures)
        s["capacity_history"] = s.get("capacity_history", [])[-31:] + [sample]
        print("capacity " + json.dumps(sample), flush=True)
        if repeat:
            self.journal.persist(s)
        elif wait:
            self.save(wait)
        return False

    def authorize(self, item, latest=False):
        validate(item)
        require("jobs" in item, "missing service revisions")
        self.fleet.guard(item, latest=latest)

    def archives(self, item, nodes):
        known = self.state["backups"].setdefault(key(item), {})
        for name, node in nodes.items():
            digest = node.artifact("archive", target(item, name))
            require(isinstance(digest, str) and len(digest) == 64
                    and known.setdefault(name, digest) == digest, "backup changed")

    def paired(self):
        return self.state.get("ha_checkpoint") or os.path.lexists("/etc/xz-ha/route.json") or os.path.lexists("/etc/xz-ha/worker.json")

    def verify_jobs(self, nodes, item):
        if not self.paired():
            return self.services.verify(item)
        import trio_stage
        writer = trio_stage.database_writer(MAIN[1])
        require(writer in MAIN, "unknown writer")
        proofs = [nodes[name].call("ha_jobs", id=key(item)) for name in MAIN]
        require(proofs[0] == proofs[1] and set(proofs[0]) == {"writer", "identity", "pair", "session"}
                and proofs[0]["session"] == self.state["ha_checkpoint"]["session"]
                and proofs[0]["writer"] == writer == trio_stage.database_writer(MAIN[1]),
                "inconsistent job ownership")
        return True

    def verify(self, item, nodes, *, publish=False):
        require(self.verify_jobs(nodes, item) is True, "background tasks unavailable")
        for name, node in nodes.items():
            route = node.control()
            require(route["active"] == item["ports"][name] and route["withdrawn"] is False,
                    "live generation mismatch on " + name)
            node.check(target(item, name))
            if publish:
                require(node.artifact("publish", target(item, name)) is True, "assets not published")
        return self.traffic(nodes).wait(dict.fromkeys(nodes, item["version"]))

    def bootstrap(self, item):
        require(not self.journal.path.exists(), "controller already initialized")
        self.authorize(item)
        self.state = dict(schema=3, live=item, previous=None, pending=None, running=None,
                          frozen=True, behind=None, backups={}, events=[], history=[], retired=[],
                          drained={}, trial=None, rollback_verified=None, baseline=key(item))
        with self.fleet.locks(HOSTS) as nodes:
            require(all(not nodes[n].blocked() for n in MAIN), "unexpected auxiliary isolation")
            self.archives(item, nodes)
            self.state["proof"] = self.verify(item, nodes, publish=True)
            self.save("adopted verified production " + key(item))

    def enqueue(self, item):
        s = self.state
        require(not s["frozen"] and not s["running"] and not s["trial"], "queue is not open")
        self.authorize(item, latest=True)
        require(not s["behind"] or s["behind"] == s["live"], "rejoin before another release")
        if item == s["pending"]:
            return
        base = s["pending"] or s["live"]
        if "config_parent" in item:
            require(not s["pending"] and not s["behind"] and item["config_parent"] == key(base)
                    and base.get("catalog_sha256") and item["catalog_sha256"] != base["catalog_sha256"]
                    and all(item[k] == base[k] for k in ("sha","version","image","assets","digest"))
                    and item["jobs"]["reader"] == base["jobs"]["reader"], "configuration base changed")
        else:
            require(base["sha"] != item["sha"] and self.fleet.ancestor(base["sha"], item["sha"]),
                    "not a cumulative new release")
        require(not s["pending"] or not base["mandatory"], "mandatory step cannot be skipped")
        held = s.get("interrupted")
        require(not held or not held["mandatory"] or item == held, "mandatory step held")
        s.pop("interrupted", None)
        require(s["live"]["sha"] in item["compatible"], "live version not compatible")
        if item.get("catalog_sha256") and (
            item.get("catalog_sha256") != base.get("catalog_sha256")
            or base["jobs"]["reader"] == base["jobs"]["worker"]
        ):
            require(item["jobs"]["reader"] == item["jobs"]["worker"], "reader must follow worker")
        if item.get("catalog_sha256") != s["live"].get("catalog_sha256"):
            require(item.get("catalog_sha256") and item["mandatory"] and item["jobs"]["worker"] == item["sha"],
                    "configuration migration requires a mandatory coordinated worker release")
        if item.get("billing_sha256") != s["live"].get("billing_sha256"):
            require(item.get("billing_sha256") and item["jobs"]["worker"] == item["sha"],
                    "price changes require a new worker with the same catalog")
        distinct(s["live"], item)
        if s["pending"]:
            s["events"].append([int(time.time()), "superseded " + key(base)])
        s["pending"] = item
        self.save("queued " + key(item))

    def backup(self, item, nodes):
        try:
            return migration_snapshot(self, item, nodes)
        except Exception as error:
            self.save("mandatory snapshot failed " + item["sha"])
            raise Unsafe("migration backup not verified") from error

    def transition(self, dest, nodes, mode, failed=None):
        s = self.state
        source = s["live"]
        trial = mode == "trial"
        rollback = mode == "rollback"
        require(mode in ("forward", "trial", "rollback"), "unknown rollout")
        require(dest is not None, "no rollback available")
        distinct(source, dest)
        if s["behind"]:
            require(s["behind"]["sha"] in dest["compatible"] and mode == "forward",
                    "offline revision not covered")
        if failed:
            require(rollback and failed in nodes, "invalid unhealthy source")
        if trial:
            require(s["frozen"] and not any(s[k] for k in ("trial", "previous", "pending", "behind")),
                    "trial needs a frozen clean baseline")
            require(all(source[k] == dest[k] for k in ("sha", "version", "image", "digest", "assets", "jobs"))
                    and not dest["mandatory"], "trial must reuse exactly the live build")
        if rollback:
            require(dest == s["previous"] and dest["sha"] in source["compatible"],
                    "no compatible rollback")
        else:
            require(source["sha"] in dest["compatible"], "missing compatibility")
        if source["jobs"]["reader"] != dest["jobs"]["reader"]:
            require(
                mode == "rollback"
                or (
                    dest.get("catalog_sha256")
                    and dest["mandatory"]
                    and dest["jobs"]["reader"] == dest["jobs"]["worker"] == dest["sha"]
                ),
                "reader requires coordinated release",
            )
        self.authorize(source)
        self.authorize(dest, latest=mode == "forward")
        if self.paired():
            if handoff.changes(source, dest):
                handoff.prepare(self, nodes, source, dest, mode == "forward")
        elif (source["jobs"]["worker"] != dest["jobs"]["worker"]
                or source.get("catalog_sha256") != dest.get("catalog_sha256")):
            require(self.services.preflight(source, dest) is True, "candidate worker unavailable")
        self.archives(source, nodes)
        self.archives(dest, nodes)
        if not self.capacity_ready(nodes, dest, mode):
            require(mode == "forward", "insufficient reserve for rehearsal or rollback")
            return
        if mode == "forward" and dest["mandatory"]:
            self.backup(dest, nodes)
            self.authorize(dest, latest=True)
            require(self.verify_jobs(nodes, source) is True, "worker changed during snapshot")
        names = sorted(nodes, key=lambda n: n != failed) if failed else tuple(nodes)
        if trial:
            s["trial"] = key(dest)
        if rollback:
            s["frozen"] = True
        s.update(running=dict(mode=mode, source=source, dest=dest, order=names, failed=failed, receipts=[]))
        if mode == "forward":
            s["pending"] = None
        self.save(mode + " preparing " + key(dest))
        for name, node in nodes.items():
            candidate = target(dest, name)
            require(node.artifact("warm", candidate) is True, "warmup failed")
            node.check(candidate)
            require(node.artifact("publish", candidate) is True, "publication failed")
        self.change(source, dest, nodes, mode, failed)

    def change(self, source, dest, nodes, mode, failed=None):
        s = self.state
        run = s["running"]
        traffic = self.traffic(nodes)
        versions = {}
        for name, node in nodes.items():
            current = node.control()["active"]
            item = dest if current == dest["ports"][name] else source
            require(current == item["ports"][name], "unknown active generation")
            if name == failed:
                require(item == source and node.artifact("confirm_failed", target(item, name)) is True,
                        "failure not independently confirmed")
            else:
                node.check(target(item, name))
            versions[name] = item["version"]
        latest = mode == "forward" and not run["receipts"]

        def confirm():
            self.authorize(dest, latest=latest)
            require(self.verify_jobs(nodes, source) is True, "service ownership changed")
            for peer in nodes.values():
                peer.control()

        for name in run["order"]:
            node = nodes[name]
            confirm()
            proof = traffic.switch(name, source["ports"][name], target(dest, name), versions, confirm)
            require(traffic.withdrawal, "no withdrawal evidence")
            latest = False
            run["receipts"].append(dict(node=name, port=dest["ports"][name],
                                        withdrawal=traffic.withdrawal, restored=proof))
            self.save(f"{mode} verified {name} {dest['ports'][name]}")
        self.finish(source, dest, nodes, mode)

    def finish(self, source, dest, nodes, mode):
        s = self.state
        run = s["running"]
        require([r["node"] for r in run["receipts"]] == list(run["order"]), "missing transition evidence")
        if self.paired():
            if handoff.changes(source, dest):
                handoff.finish(self, nodes, source, dest)
            else:
                require(self.verify_jobs(nodes, dest), "pair changed")
        else:
            require(self.services.handoff(source, dest) is True, "worker handoff unconfirmed")
        s["proof"] = self.verify(dest, nodes)
        s["history"].append(dict(mode=mode, source=key(source), dest=key(dest), receipts=run["receipts"]))
        if mode == "forward" and s["previous"]:
            s.setdefault("obsolete", []).append(s["previous"])
        if mode == "rollback" and not s["trial"]:
            s.setdefault("obsolete", []).append(source)
        s["retired"] = [x for x in s["retired"] if x != dest] + [source]
        s["drained"].pop(key(dest), None)
        s.update(live=dest, previous=None if mode == "rollback" else source, running=None,
                 rollback_verified=None)
        if mode == "rollback" and s["trial"]:
            require(s["trial"] == key(source), "wrong trial generation")
            s["trial"] = None
            s["rehearsal"] = dict(candidate=key(source), restored=key(dest))
        self.save(mode + " complete " + key(dest))

    def recover(self, nodes):
        """Never infer a cut from a missing reply. Reconcile the actual ports under all locks."""
        s = self.state
        run = s["running"]
        source, dest = run["source"], run["dest"]
        require(source == s["live"] and set(run["order"]) == set(nodes), "inconsistent journal")
        require(all(nodes[n].blocked() is bool(s["behind"]) for n in MAIN), "unexpected fence")
        for item in (source, dest):
            self.authorize(item)
            self.archives(item, nodes)
        changed, withdrawn, versions = [], [], {}
        for name, node in nodes.items():
            route = node.control()
            item = dest if route["active"] == dest["ports"][name] else source
            require(route["active"] == item["ports"][name], "unrecognized generation")
            node.check(target(item, name))
            versions[name] = item["version"]
            if item == dest:
                changed.append(name)
            if route["withdrawn"]:
                withdrawn.append(name)
        require(len(withdrawn) <= 1, "multiple withdrawals")
        if len(run["receipts"]) == len(nodes):
            require(not withdrawn and set(changed) == set(nodes), "incomplete handoff")
            return self.finish(source, dest, nodes, run["mode"])
        require(not run.get("failed"), "inspect failed generation before recovery")
        require(self.verify_jobs(nodes, source) is True, "worker identity uncertain")
        for name in withdrawn:
            port = (dest if name in changed else source)["ports"][name]
            nodes[name].control("restore", **{"from": port})
            time.sleep(3)
        traffic = self.traffic(nodes)
        traffic.wait(versions)
        for name in reversed(changed):
            nodes[name].check(target(source, name))
            traffic.switch(name, dest["ports"][name], target(source, name), versions,
                           lambda: self.authorize(source))
            self.save("reverted partial change on " + name)
        s["proof"] = self.verify(source, nodes)
        s["history"].append(dict(mode="aborted", source=key(source), dest=key(dest), receipts=run["receipts"]))
        if run["mode"] == "trial":
            s["trial"] = None
        if run["mode"] == "forward":
            s["interrupted"] = dest
        s["running"] = None
        self.save("source restored, operator review required")

    def cleanup(self, nodes):
        s = self.state
        if (not s.get("obsolete") or any(s[k] for k in
                ("running", "pending", "retired", "frozen", "behind", "trial"))
                or s["rollback_verified"] != key(s["live"]) or set(nodes) != set(HOSTS)):
            return
        keep = sorted({key(s["live"]), key(s["previous"]), s["baseline"], s["rehearsal"]["candidate"]})
        for item in list(s["obsolete"]):
            identifier = key(item)
            if identifier in keep or (item["sha"] in (
                    *s["live"]["jobs"].values(), *s["previous"]["jobs"].values()) and not
                    any(shared_config(item,r) for r in (s["live"],s["previous"]))):
                continue
            require(set(s["drained"][identifier]) == set(nodes), "missing drain receipts")
            plans = {name: n.retention("plan", item, keep) for name, n in nodes.items()}
            require(all(plans.values()), "incomplete retention proof")
            for name, n in nodes.items():
                require(n.retention("prune", item, keep) == plans[name], "retention drift")
            s["obsolete"].remove(item)
            self.save("reclaimed verified superseded generation " + identifier)

    def drain(self, nodes):
        s = self.state
        for item in list(s["retired"]):
            done = s["drained"].setdefault(key(item), [])
            for name, node in nodes.items():
                if name in done or item["ports"][name] == node.control()["active"]:
                    continue
                action = "park" if key(item) == s["baseline"] else "retire"
                if node.artifact(action, target(item, name)) is True:
                    done.append(name)
                    self.save("drained " + name + " " + key(item))
            if set(done) == set(HOSTS):
                s["retired"].remove(item)
                if s.get("rehearsal", {}).get("candidate") == key(item):
                    s["rehearsal"]["drained"] = list(done)
                self.save("parked " + key(item))

    def verify_fallback(self, nodes):
        s = self.state
        previous = s["previous"]
        if not previous or s["retired"] or s["behind"] or s["rollback_verified"] == key(s["live"]):
            return
        self.authorize(previous)
        require(previous["sha"] in s["live"]["compatible"], "rollback no longer covered")
        self.archives(previous, nodes)
        if not self.capacity_ready(nodes, previous, "standby"):
            return
        historical = key(previous) == s["baseline"]
        if not (historical and s.get("baseline_verified") == key(s["live"])):
            for name, node in nodes.items():
                old = target(previous, name)
                require(node.artifact("warm", old) is True, "standby not ready")
                node.check(old)
                action = "park" if historical else "retire"
                require(node.artifact(action, old) is True, "standby did not drain")
        if historical:
            # The original Web instances have Docker-assigned addresses. The
            # rehearsed fixed-address twins are the durable rollback generation.
            standby = approved(s["rehearsal"]["candidate"])
            self.authorize(standby)
            self.archives(standby, nodes)
            require(set(s["drained"][key(standby)]) == set(HOSTS), "standby not parked")
            s["baseline_verified"] = key(s["live"])
            self.save("original generation verified before parking")
            for node in nodes.values():
                require(node.retention("retire_baseline", previous, [key(standby)]) is True,
                        "baseline still draining")
            s["previous"] = previous = standby
        if self.paired() and handoff.changes(s["live"], previous):
            handoff.prepare(self, nodes, s["live"], previous, False)
        s["rollback_verified"] = key(s["live"])
        self.save("verified standby " + key(previous))

    def network(self):
        """Only a confirmed network incident can own an automatic rejoin."""
        s = self.state
        root = self.journal.root
        if s["frozen"] or s["trial"] or s["running"] or not (root / "network.enabled").exists():
            return
        local = network.report(root)
        if not network.fresh(local, MAIN[1]):
            return
        if s["behind"]:
            if (not s.get("auto_aux") or local["healthy"] < network.STABLE or s["pending"]
                    or time.time() - s["auto_aux"] < network.STABLE):
                return
            with self.fleet.locks(HOSTS) as nodes:
                if not network.ready(nodes):
                    return
                try:
                    self.rejoin(nodes)
                except Exception:
                    # No automatic second switch after an ambiguous acknowledgement.
                    s["frozen"] = True
                    self.save("automatic rejoin requires reconciliation")
                    raise
            return
        if local["down"] < network.SAMPLES:
            return
        with self.fleet.locks(MAIN) as nodes:
            if not network.outage(nodes):
                return
            live = s["live"]
            require(self.verify_jobs(nodes, live) is True, "main services unavailable")
            for name, node in nodes.items():
                route = node.control()
                require(not node.blocked() and not route["withdrawn"] and route["active"] == live["ports"][name],
                        "main route drift")
                node.check(target(live, name))
            self.authorize(live)
            if not network.outage(nodes):
                return
            try:
                s["auto_aux"] = int(time.time())
                self.isolate(nodes, automatic=True)
            except Exception:
                s["frozen"] = True
                self.save("automatic isolation requires reconciliation")
                raise

    def collect_frozen_network(self):
        """Poll each remote independently. A lost peer must not age out its sibling."""
        path = self.journal.root / "peer-network.json"
        peers = {}
        if path.exists():
            try:
                previous = json.loads(trusted(path).read_bytes())
                if isinstance(previous, dict):
                    peers = previous
            except (OSError, ValueError):
                print("unreadable peer network history", file=sys.stderr)
        for name in (MAIN[0], AUX):
            if name == AUX and self.state["behind"]:
                peers.pop(name, None)
                continue
            try:
                with self.fleet.locks((name,)) as nodes:
                    row = nodes[name].call("network")
                    require(isinstance(row, dict) and row.get("host") == name
                            and type(row.get("at")) is int and isinstance(row.get("recent"), dict),
                            "invalid peer network report")
                    peers[name] = row
            except (Unsafe, Unhealthy, OSError, ValueError, subprocess.SubprocessError) as error:
                # Preserve the original sample time so stale data still raises an alert.
                print(f"network report unavailable: {name} {type(error).__name__}", file=sys.stderr)
        network.write(path, peers)

    def reserve_auxiliary(self, nodes):
        live = self.state["live"]
        nodes[AUX].check(target(live, AUX))
        slot = nodes[AUX].call("spare", id=key(live))
        require(slot["base"] == key(live), "wrong auxiliary reservation")
        network.write(self.journal.root / "aux-slot", slot)

    def isolate(self, nodes, *, automatic=False):
        s = self.state
        require(not s["frozen"] and not s["behind"] and (automatic or not s["retired"]), "cannot isolate now")
        if not automatic:
            self.authorize(s["live"])
        s["behind"] = s["live"]
        self.save("isolating auxiliary")
        for name in MAIN:
            nodes[name].fence(True)
        time.sleep(5)
        s["proof"] = self.verify(s["live"], nodes)
        s.pop("skew_rounds", None)
        self.save("both ingresses exclude auxiliary")

    def rejoin(self, nodes):
        s = self.state
        old, live = s["behind"], s["live"]
        require(old, "no auxiliary isolation")
        pair = {h: nodes[h] for h in MAIN}
        self.authorize(live)
        for ingress in pair.values():
            ingress.fence(True)
        time.sleep(5)
        self.verify(live, pair)
        node = nodes[AUX]
        if s.get("offline") == key(live) and old != live:
            node.check(target(old, AUX))
            trio_offline.send(node, old, live)
            s.pop("offline")
            self.save("signed auxiliary artifact staged " + key(live))
        self.archives(live, nodes)
        current = node.control()
        require(current["active"] in (old["ports"][AUX], live["ports"][AUX]), "unexpected auxiliary")
        if current["active"] != live["ports"][AUX]:
            node.check(target(old, AUX))
            require(old["sha"] in live["compatible"] and self.capacity_ready(nodes, live, "rejoin"),
                    "cannot catch up")
            new = target(live, AUX)
            require(node.artifact("warm", new) is True, "auxiliary warmup")
            node.check(new)
            require(node.artifact("publish", new) is True, "auxiliary assets")
            if not current["withdrawn"]:
                node.control("withdraw", **{"from": current["active"]})
            self.verify(live, pair)
            self.traffic(nodes)._drain(AUX, current["active"])
            self.authorize(live)
            require(node.idle() and all(p.blocked() for p in pair.values()), "auxiliary drain not proven")
            node.control("switch", **{"from": current["active"], "to": new["port"]})
        node.check(target(live, AUX))
        if node.control()["withdrawn"]:
            node.control("restore", **{"from": live["ports"][AUX]})
        proof = self.verify(live, pair)
        if s.get("auto_aux") and not network.ready(nodes):
            return
        try:
            for ingress in pair.values():
                ingress.fence(False)
            time.sleep(3)
            s["proof"] = self.verify(live, nodes)
            if s.get("auto_aux"):
                require(network.ready(nodes), "instability during rejoin")
        except Exception:
            try:
                pair[MAIN[0]].fence(True)
            finally:
                pair[MAIN[1]].fence(True)
            s["proof"] = proof
            raise
        s["behind"] = None
        s.pop("auto_aux", None)
        s.pop("skew_rounds", None)
        self.save("verified auxiliary rejoin")

    def run(self, cmd, item=None):
        with self.journal.lock():
            if cmd == "initialize":
                return self.bootstrap(item)
            s = self.state = self.journal.read()
            require(s["schema"] == 3, "wrong controller state")
            if cmd == "network":
                return self.network()
            if cmd == "freeze":
                s["frozen"] = True
                return self.save("operator freeze")
            if cmd in ("enqueue", "enqueue-offline"):
                if cmd == "enqueue-offline":
                    require(s["behind"] == s["live"] and not s["pending"] and not s["retired"]
                            and not s["frozen"] and not s["running"], "not a clean isolated pair")
                    with self.fleet.locks(MAIN) as nodes:
                        require(all(node.blocked() for node in nodes.values()), "isolation not confirmed")
                        self.verify(s["live"], nodes)
                        self.archives(item, nodes)
                        trio_offline.permit(s["live"], item)
                        s["offline"] = key(item)
                else:
                    require(not s.get("offline") and not s.get("auto_aux"), "use enqueue-offline")
                return self.enqueue(item)
            if cmd == "hold":
                require(s["frozen"] and s["pending"] and not s["running"], "nothing pending to set aside")
                s["interrupted"], s["pending"] = s["pending"], None
                s.pop("offline", None)
                return self.save("operator held pending " + key(s["interrupted"]))
            if cmd == "recover":
                require(s["running"], "no interrupted transition")
                s["frozen"] = True
                self.save("operator reconciliation")
                with self.fleet.locks(MAIN if s["behind"] else HOSTS) as nodes:
                    return self.recover(nodes)
            if cmd == "tick" and s["frozen"] and (self.journal.root / "network.enabled").exists():
                self.collect_frozen_network()
            if s["running"]:
                if not s["frozen"]:
                    s["frozen"] = True
                    self.save("interrupted transition requires review")
                raise Unsafe("unresolved transition")
            if cmd == "tick" and s["frozen"]:
                return
            if cmd == "snapshot":
                require(s["frozen"] and item["mandatory"], "manual migration needs a frozen queue and approval")
            if cmd == "tick" and (self.journal.root / "network.enabled").exists() and not s["behind"]:
                local = network.report(self.journal.root)
                if network.fresh(local, MAIN[1]) and local["down"]:
                    self.network()
                    if not s["behind"]:
                        return DEFERRED
            pair = cmd == "isolate-aux" or (s["behind"] and cmd != "rejoin")
            with self.fleet.locks(MAIN if pair else HOSTS) as nodes:
                try:
                    result = self.dispatch(cmd, item, nodes)
                    if cmd == "tick" and result is not DEFERRED and not s["frozen"] and not s["running"]:
                        publish_success(self.journal.root, s["live"]["sha"])
                    return result
                except Exception as error:
                    if (cmd not in ("verify", "resume", "resume-isolated", "snapshot-drill", "reserve-aux")
                            and (s["running"] or cmd != "tick" or not isinstance(error, Throttled))):
                        s["frozen"] = True
                        self.save("frozen " + type(error).__name__)
                    raise

    def dispatch(self, cmd, item, nodes):
        s = self.state
        if cmd == "isolate-aux":
            return self.isolate(nodes)
        if cmd == "rejoin":
            return self.rejoin(nodes)
        require(all(nodes[n].blocked() is bool(s["behind"]) for n in MAIN), "unexpected fence state")
        if cmd == "tick" and (self.journal.root / "network.enabled").exists():
            peers = {name: node.call("network") for name, node in nodes.items() if name != MAIN[1]}
            network.write(self.journal.root / "peer-network.json", peers)
        try:
            proof = self.verify(s["live"], nodes)
        except WeightSkew:
            # Only an idle periodic check may skip this round. All release
            # operations, including their initial verification, stay strict.
            if cmd != "tick" or any(s[k] for k in ("pending", "retired", "trial")):
                raise
            rounds = s.get("skew_rounds", 0) + 1
            s["skew_rounds"] = rounds
            if rounds >= SKEW_LIMIT:
                raise
            self.save(f"ingress weight skew {rounds}/{SKEW_LIMIT}, deferred until next tick")
            return DEFERRED
        except Unhealthy as failure:
            if (cmd != "tick" or not s["previous"] or s["rollback_verified"] != key(s["live"])
                    or s["pending"] or s["behind"] or str(failure) not in nodes):
                raise
            node = nodes[str(failure)]
            require(node.artifact("confirm_failed", target(s["live"], str(failure))) is True,
                    "unconfirmed failure")
            self.transition(s["previous"], nodes, "rollback", str(failure))
            return
        if cmd == "tick" and s.pop("skew_rounds", 0):
            self.save("ingress weights verified after skew")
        if cmd == "reserve-aux":
            require(not any(s[k] for k in ("pending", "frozen", "retired", "behind", "trial")), "not idle")
            self.reserve_auxiliary(nodes)
            return
        if cmd == "verify":
            print(json.dumps(proof))
            return
        if cmd in ("snapshot", "snapshot-drill"):
            require(not s["pending"] and not s["trial"] and not s["retired"], "release activity pending")
            if cmd == "snapshot-drill":
                self.authorize(s["live"])
                return migration_snapshot(self, s["live"], nodes, drill=True)
            self.authorize(item, latest=True)
            return self.backup(item, nodes)
        if cmd == "trial":
            return self.transition(item, nodes, "trial")
        if cmd == "rollback":
            require(not s["pending"] and not s["behind"], "pending work or isolated node")
            return self.transition(s["previous"], nodes, "rollback")
        if cmd in ("resume", "resume-isolated"):
            require(s["frozen"] and not s["pending"] and not s["trial"] and not s["retired"],
                    "not cleanly frozen")
            if cmd == "resume-isolated":
                require(s["behind"] == s["live"] and set(nodes) == set(MAIN)
                        and not s.get("auto_aux") and not s.get("offline") and not s.get("interrupted")
                        and s["events"][-1][1] == "frozen WeightSkew" and s["proof"] == proof,
                        "requires a verified manual isolation and weight-only freeze")
                # A later failed command must not hide a prior operator or fault freeze.
                for _, event in reversed(s["events"][:-1]):
                    if event.startswith("ingress weight"):
                        continue
                    require(event == "both ingresses exclude auxiliary"
                            or event.startswith("operator resumed isolated queue "), "unverified isolation history")
                    break
                else:
                    raise Unsafe("missing isolation history")
                for name, other in (MAIN, MAIN[::-1]):
                    row = nodes[name].call("network")
                    require(network.fresh(row, name) and row["links"][other]["mesh"]["bad"] == 0,
                            "primary link not healthy")
            else:
                require(not s["behind"] and set(nodes) == set(HOSTS), "not cleanly frozen")
            receipt = s.get("rehearsal")
            require(receipt and set(receipt.get("drained", [])) == set(HOSTS),
                    "full rehearsal and drain required")
            self.authorize(s["live"])
            self.archives(s["live"], nodes)
            s["proof"] = proof
            s["frozen"] = False
            s.pop("skew_rounds", None)
            queue = "isolated" if s["behind"] else "empty"
            self.save(f"operator resumed {queue} queue " + key(s['live']))
            return
        require(cmd in ("tick", "drain"), "unknown operation")
        require(not s["trial"], "rollback the rehearsal first")
        self.drain(nodes)
        if cmd == "tick":
            if (s["pending"] and (not s["retired"] or s["behind"])
                    and (not s["previous"] or s["rollback_verified"] == key(s["live"]))):
                self.transition(s["pending"], nodes, "forward")
            else:
                self.verify_fallback(nodes)
                self.cleanup(nodes)
                root = self.journal.root
                if ((root / "network.enabled").exists() and not s["behind"] and not s["retired"]
                        and not s["pending"] and s["rollback_verified"] == key(s["live"])):
                    slot = root / "aux-slot"
                    if not slot.exists() or json.loads(trusted(slot).read_bytes())["base"] != key(s["live"]):
                        self.reserve_auxiliary(nodes)


def tick(ctl):
    marker = ctl.journal.root / "lock-busy"
    try:
        result = ctl.run("tick")
    except LockBusy as error:
        name = str(error)
        if not marker.exists():
            marker.touch(mode=0o600, exist_ok=False)
            raise SystemExit(50) from None
        raise SystemExit({AUX: 46, MAIN[1]: 47, MAIN[0]: 52}[name]) from None
    except Exception:
        marker.unlink(missing_ok=True)
        raise
    marker.unlink(missing_ok=True)
    return result


def main():
    os.umask(0o077)
    require(__debug__ and os.geteuid() == 0, "root required")
    parser = argparse.ArgumentParser()
    parser.add_argument("operation", choices=[
        "initialize", "snapshot", "snapshot-drill", "status", "enqueue", "tick", "trial",
        "rollback", "drain", "recover", "hold", "freeze", "resume", "verify", "isolate-aux", "rejoin",
        "network", "reserve-aux", "enqueue-offline", "resume-isolated",
    ])
    parser.add_argument("manifest", nargs="?", type=Path)
    args = parser.parse_args()
    trusted(ROOT, directory=True)
    require(trusted(ROOT / "host").read_text().strip() == "vps", "not the coordinator")
    import trio_jobs
    ctl = Controller(ROOT, Fleet(), trio_jobs)
    if args.operation == "status":
        print(json.dumps(ctl.journal.read(), indent=2))
        return
    manifest = None
    if args.operation in ("initialize", "snapshot", "trial", "enqueue", "enqueue-offline"):
        manifest = json.loads(trusted(args.manifest).read_bytes())
        require(approved(key(manifest)) == manifest, "approval missing")
    else:
        require(args.manifest is None, "no manifest expected")
    if args.operation != "tick":
        result = ctl.run(args.operation, manifest)
        if args.operation in ("snapshot", "snapshot-drill"):
            print(json.dumps({k: result[k] for k in ("number", "sha", "created", "sha256", "drill")}))
        return
    try:
        if tick(ctl) is DEFERRED:
            return
    except Throttled:
        raise SystemExit(43) from None
    except UnconfirmedLock as error:
        raise SystemExit({AUX: 41, MAIN[1]: 42, MAIN[0]: 51}[str(error)]) from None
    state = ctl.journal.read()
    require(not state["frozen"] and not state["running"], "check frozen queue")
    print("verified", state["live"]["version"], state["events"][-1][1])


if __name__ == "__main__":
    main()
