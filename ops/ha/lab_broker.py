"""Isolated lab only. Evidence arrives over a privileged docker exec pipe."""

import json
import pwd
import sys
from pathlib import Path
from broker import Broker, etcd_client

from fencing import Election, encode
from providers import PowerPlane, Instance

scope, old_provider, node, mode = sys.argv[1:]
if (not Path("/.dockerenv").exists() or not scope.startswith("xzlab")
        or Path("/run/lab-scope").read_text() != scope):
    sys.exit("disposable container rehearsal only")


txn = etcd_client(Path("/labdata/tls"), Path("/run/lab-cluster").read_text(), 2378)


class DockerPlane(PowerPlane):
    """Exercise the real provider parsers without mounting keys or using HTTPS."""

    def __init__(self, target):
        self.target = target
        self.http = self

    def open(self, req, timeout):
        expected = {"orange": "https://control.orangevps.com/api/v1/servers/11/stop",
                    "contabo": "https://api.contabo.com/v1/compute/instances/11/actions/stop"}
        body = {"force": True} if self.target.provider == "orange" else {}
        if (req.full_url != expected[self.target.provider] or req.get_method() != "POST"
                or json.loads(req.data) != body):
            raise ValueError("unexpected power request")
        print(json.dumps({"power": 11}), flush=True)
        if json.loads(sys.stdin.readline()) is not True:
            raise ValueError("lab action rejected")
        raise TimeoutError("simulated lost acknowledgement")

    def secret(self, name):
        return "lab-only"

    def request(self, url, token=None, form=None):
        if url == "https://auth.contabo.com/auth/realms/contabo/protocol/openid-connect/token":
            return {"access_token": "lab-only"}
        if token != "lab-only":
            raise ValueError("unexpected credential")
        if url == "https://api.contabo.com/v1/users":
            return {"data": [dict(email="lab-only", enabled=True, owner=True, customerId=1, tenantId=2)]}
        if url == "https://control.orangevps.com/api/v1/account":
            return {"data": dict(id=1, roles=[{"permissions": [{"name": "power off servers"}]}])}
        target = self.target
        base = {"orange": "https://control.orangevps.com/api/v1/servers/",
                "contabo": "https://api.contabo.com/v1/compute/instances/"}[target.provider]
        if url != base + str(target.number) or form is not None:
            raise ValueError("unexpected request")
        print(json.dumps({"provider": target.provider, "number": target.number}), flush=True)
        obj = json.loads(sys.stdin.readline())
        if target.provider == "orange":
            return {"data": dict(obj, project={"is_owner": True}, user={"id": 1})}
        return {"data": [dict(obj, customerId=1, tenantId=2)]}


def inhibited(target):
    print(json.dumps({"restart": target.number}), flush=True)
    return json.loads(sys.stdin.readline()) is True


members = {"old": Instance(old_provider, 11, "old", "192.0.2.11"),
           "next": Instance("contabo" if old_provider == "orange" else "orange", 22, "next", "192.0.2.22")}
members["aux"] = Instance("orange", 33, "aux", "192.0.2.33")
system = str(int(Path("/run/lab-system").read_text()))
plane = DockerPlane(members["old"])
election = Election(txn, scope, system, members)
key = encode(election.prefix + "last-writer")
if mode.startswith("observe-"):
    from witness import observe
    observe(election, node, {"old": mode.split("-")[1]}, (5432, 2380))
    sys.exit(1)
if mode in ("seed", "commission"):
    seed = txn({"compare": [
        {"key": key, "target": "VERSION", "version": "0"},
        {"key": encode(election.prefix + "leader"), "target": "VALUE", "value": encode("old")},
        {"key": encode(election.prefix + "initialize"), "target": "VALUE", "value": encode(system)}
    ], "success": [
        *([{"request_put": {"key": encode(election.prefix + "power-enabled"), "value": encode(json.dumps(election.policy()))}}] if mode == "seed" else []),
        {"request_put": {"key": key, "value": encode(json.dumps(election.record("old")))}},
        {"request_put": {"key": encode(election.prefix + "boot-policy"), "value": encode(json.dumps(election.policy()))}}
    ]})
    if not seed.get("succeeded"):
        sys.exit("cannot seed writer")

if mode == "commission":
    sys.exit(0)
pg = pwd.getpwnam("postgres")
broker = Broker(election, node, plane, inhibited, pg.pw_uid, pg.pw_uid, ["old","next"], route_uid=pg.pw_uid)
broker.serve(pg.pw_gid, lambda event: print(event, flush=True))
