"""Compare and swap the last possible writer before releasing a promotion."""

import base64
import json
import re
import time
from dataclasses import asdict

from providers import confirmed


def encode(value):
    return base64.b64encode(value.encode()).decode()


class Election:
    def __init__(self, transaction, scope, system_id, members):
        self.transaction = transaction
        self.scope = scope
        self.members = members
        self.system_id = system_id
        self.prefix = "/service/" + scope + "/"

    def record(self, name):
        return {"node": name, "instance": asdict(self.members[name]), "system": self.system_id}

    def policy(self):
        return {"mode": "replica-only-v1", "members": {k: self.record(k) for k in self.members}}

    def snapshot(self):
        keys = ["initialize", "leader", "sync", "config", "last-writer", "boot-policy"]
        result = self.transaction({"success": [
            {"request_range": {"key": encode(self.prefix + name)}} for name in keys
        ]})
        checks = []
        values = {}
        for name, response in zip(keys, result["responses"]):
            item, = response["response_range"]["kvs"]
            if item["key"] != encode(self.prefix + name) or (name == "leader" and not int(item.get("lease", 0))):
                raise ValueError("invalid DCS state")
            if name == "leader":
                values["lease"] = item["lease"]
            values[name] = base64.b64decode(item["value"]).decode()
            checks.append({"key": item["key"], "target": "MOD", "result": "EQUAL",
                           "mod_revision": item["mod_revision"]})
        config = json.loads(values["config"])
        if (values["initialize"] != self.system_id or values["leader"] not in self.members
                or json.loads(values["sync"])["leader"] != values["leader"]
                or config.get("pause") or config.get("failsafe_mode")
                or config.get("synchronous_mode") is not True or config.get("synchronous_mode_strict") is not True
                or config.get("check_timeline") is not True):
            raise ValueError("invalid DCS state")
        if json.loads(values["boot-policy"]) != self.policy():
            raise ValueError("boot policy not verified")
        return values, checks

    def permits(self, node, operation):
        values, checks = self.snapshot()
        leader = values["leader"]
        if json.loads(values["last-writer"]) != self.record(leader):
            return False
        if operation in ("worker", "route") and node != leader:
            return False
        if operation in ("boot", "source") and node == leader:
            return False
        if operation not in ("boot", "worker", "arm", "route", "source", "backup") or node not in self.members:
            return False
        # Read the live Patroni member under the same election, not a cached REST result.
        key = encode(self.prefix + "members/" + leader)
        result = self.transaction({"compare": checks, "success": [{"request_range": {"key": key}}]})
        if not result.get("succeeded"):
            return False
        item, = result["responses"][0]["response_range"]["kvs"]
        member = json.loads(base64.b64decode(item["value"]))
        if (item.get("lease") != values["lease"] or member["role"] not in ("primary", "master")
                or member["state"] != "running" or member.get("pause")):
            return False
        if operation in ("source", "backup"):
            revision, = [c["mod_revision"] for c in checks if c["key"] == encode(self.prefix + "last-writer")]
            return dict(leader=leader, revision=revision, lease=values["lease"])
        return True

    def reserve_stop(self, old, candidate, checks, request_id, deadline):
        # Each surviving node must independently observe sustained failure.
        peers = sorted(set(self.members) - {old})
        if len(peers) != 2 or candidate not in peers:
            return False
        revision, = [c["mod_revision"] for c in checks if c["key"] == encode(self.prefix + "last-writer")]
        names = ["power-enabled", *("witness/" + peer for peer in peers)]
        rows = self.transaction({"success": [
            {"request_range": {"key": encode(self.prefix + n)}} for n in names
        ]})["responses"]
        compare = list(checks)
        now = time.time()
        for name, row in zip(names, rows, strict=True):
            if not row["response_range"].get("kvs"):
                return False
            item, = row["response_range"]["kvs"]
            if item["key"] != encode(self.prefix + name):
                return False
            value = json.loads(base64.b64decode(item["value"]))
            if name == "power-enabled":
                if value != self.policy():
                    return False
            elif (value["writer"] != old or value["revision"] != revision
                  or value["observer"] != name.split("/")[1]
                  or not 0 <= now - value["observed"] <= 8
                  or value["duration"] < 45 or value["samples"] < 10):
                return False
            compare.append({"key": item["key"], "target": "MOD", "result": "EQUAL",
                            "mod_revision": item["mod_revision"]})
        receipt = "power-attempt/" + revision
        for name in ("maintenance", "failover", "members/" + old, receipt):
            compare.append({"key": encode(self.prefix + name), "target": "VERSION",
                            "result": "EQUAL", "version": "0"})
        if time.monotonic() >= deadline:
            return False
        result = self.transaction({"compare": compare, "success": [{"request_put": {
            "key": encode(self.prefix + receipt), "value": encode(json.dumps(
                dict(writer=old, candidate=candidate, request_id=request_id, timestamp=now)))}}]})
        return result.get("succeeded") is True and time.monotonic() < deadline

    def authorize(self, candidate, request, read, inhibited, budget=3, power=None):
        start = time.monotonic()
        nonce = request["nonce"]
        if not re.fullmatch("[0-9a-f]{64}", nonce) or request != {
            "scope": self.scope, "candidate": candidate, "nonce": nonce
        }:
            return False
        values, checks = self.snapshot()
        if values["leader"] != candidate:
            return False
        prior = json.loads(values["last-writer"])
        old = prior["node"]
        source, dest = self.members[old], self.members[candidate]
        if (old == candidate or prior != self.record(old)
                or (source.provider, source.number) == (dest.provider, dest.number)):
            return False
        if power is not None:
            obj, allowed = read(source)
            if not allowed:
                return False
            if source.state(obj) == "running":
                if inhibited(source):
                    power.stop_once(source, lambda rid: self.reserve_stop(
                        old, candidate, checks, rid, start + budget - 4))
                # Always release this election. A later hook must obtain fresh observations.
                return False
            if source.state(obj) != "stopped":
                return False
        if not confirmed(self.members[old], read, inhibited) or time.monotonic() - start > budget:
            return False
        # Reserve the candidate even if we lose the reply. Never roll back on timeout.
        for name in ("maintenance", "failover", "members/" + old):
            checks.append({"key": encode(self.prefix + name), "target": "VERSION",
                           "result": "EQUAL", "version": "0"})
        nonce_key = encode(self.prefix + "fence-nonces/" + nonce)
        checks.append({"key": nonce_key, "target": "VERSION", "version": "0", "result": "EQUAL"})
        result = self.transaction({"compare": checks, "success": [
            {"request_put": {"key": encode(self.prefix + "last-writer"),
                             "value": encode(json.dumps(self.record(candidate)))}},
            {"request_put": {"key": nonce_key, "value": encode(candidate)}}
        ]})
        return result.get("succeeded") is True and time.monotonic() - start < budget + 0.5
