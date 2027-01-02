"""Serial, deny-by-default Unix broker. Power operations require explicit local and quorum enrollment."""

import grp
import json
import os
import pwd
import re
import socket
import ssl
import struct
import sys
import time
from pathlib import Path
from urllib.error import HTTPError
from urllib.request import HTTPSHandler, ProxyHandler, Request, build_opener

from adoption import consume
from fencing import Election
from legacy_guard import inspect_host
from providers import ControlPlane, Instance, NoRedirect, PowerPlane

SOCKET = Path("/run/xz-fencing/broker.sock")
ROOT = Path("/etc/xz-ha")


def policy():
    path = ROOT / "broker.json"
    for item in (ROOT, path):
        info = item.lstat()
        if item.resolve() != item or info.st_uid or info.st_mode & 0o077:
            raise PermissionError("invalid local fencing policy")
    if not path.is_file() or path.stat().st_nlink != 1:
        raise PermissionError("invalid local fencing file")
    return json.loads(path.read_bytes())


def armed_plane(cfg, directory):
    current = policy()
    if (current.get("allow_power") is not True or
            json.dumps(current, sort_keys=True) != json.dumps(dict(cfg, allow_power=True), sort_keys=True)):
        raise PermissionError("power policy disabled or inventory changed")
    return PowerPlane(directory)


class Broker:
    def __init__(self, election, node, plane, inhibited, postgres_uid, worker_uid, candidates, blockers=None, route_uid=None,
                 local_config=None):
        self.election = election
        self.node = node
        self.plane = plane
        self.inhibited = inhibited
        self.postgres_uid = postgres_uid
        self.worker_uid = worker_uid
        self.candidates = candidates
        self.blockers = blockers
        self.route_uid = route_uid
        self.local_config = local_config
        self.armed = False

    def restart_blocked(self, target):
        # A verified enrollment of the cold-start gate must still be present.
        # Its revision is also pinned by the final election transaction.
        values, _ = self.election.snapshot()
        previous = json.loads(values["last-writer"])
        return (values["leader"] == self.node and self.election.members[previous["node"]] == target
                and (self.inhibited is None or self.inhibited(target)))

    def permit(self, uid, request):
        action = request.get("operation", "promote")
        if (request.get("scope") != self.election.scope or request.get("candidate") != self.node
                or not re.fullmatch("[a-f0-9]{64}", request.get("nonce", ""))):
            return False
        if action == "backup" and uid == 0 and self.node == "vps-contabo":
            grant = self.election.permits(self.node, action)
            return dict(grant, system=self.election.system_id) if grant else False
        if action == "route" and uid == self.route_uid:
            target = request.get("target")
            return target in self.candidates and self.election.permits(target, "route")
        if action == "adopt" and uid == self.postgres_uid:
            self.armed = False
            if self.blockers and self.blockers():
                return False
            return consume(request, self.election.system_id)
        if action in ("boot", "source") and uid == self.postgres_uid:
            # Even a failed boot invalidates this process's previous authorization.
            self.armed = False
            return (request.get("system") == self.election.system_id
                    and self.election.permits(self.node, action))
        if self.node not in self.candidates:
            return False
        if action == "arm" and uid == 0:
            self.armed = False
            if self.blockers and self.blockers():
                return False
            if not self.election.permits(self.node, "arm"):
                return False
            if self.local_config is not None:
                self.plane = armed_plane(self.local_config, self.plane.directory)
            self.armed = True
            return self.armed
        if not self.armed:
            return False
        if action == "worker" and uid == self.worker_uid:
            return self.election.permits(self.node, "worker")
        if action == "promote" and uid == self.postgres_uid:
            if self.blockers and self.blockers():
                return False
            if self.local_config is not None:
                self.plane = armed_plane(self.local_config, self.plane.directory)
            return self.election.authorize(self.node, request, self.plane.read, self.restart_blocked, budget=14,
                                           power=self.plane if isinstance(self.plane, PowerPlane) else None)
        return False

    def serve(self, gid, notify=None):
        SOCKET.parent.mkdir(mode=0o755, exist_ok=True)
        directory = SOCKET.parent.lstat()
        if directory.st_uid or directory.st_mode & 0o022 or SOCKET.parent.is_symlink():
            raise PermissionError("unsafe runtime directory")
        if SOCKET.is_socket():
            SOCKET.unlink()
        with socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET) as listener:
            listener.bind(str(SOCKET))
            os.chown(SOCKET, 0, gid)
            os.chmod(SOCKET, 0o660)
            listener.listen(8)
            if notify:
                notify("ready")
            while True:
                client, _ = listener.accept()
                with client:
                    try:
                        client.settimeout(1)
                        _, uid, _ = struct.unpack("3i", client.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
                        raw, _, flags, _ = client.recvmsg(1024)
                        if flags & socket.MSG_TRUNC:
                            continue
                        request = json.loads(raw)
                        decision = self.permit(uid, request)
                        if decision:
                            reply = dict(request, decision="granted")
                            if request.get("operation") in ("source", "backup"):
                                reply["source"] = decision
                            client.sendall(json.dumps(reply).encode())
                            if "operation" not in request and notify:
                                notify("promoted")
                    except Exception as exc:
                        print("broker denied:", type(exc).__name__, file=sys.stderr, flush=True)


def etcd_client(directory, cluster_id, port=2379, identity=None):
    tls = ssl.create_default_context(cafile=str(directory / "etcd-ca.pem"))
    tls.load_cert_chain(directory / "broker.pem", directory / "broker.key")
    http = build_opener(HTTPSHandler(context=tls), NoRedirect(), ProxyHandler({}))

    endpoint = f"https://127.0.0.1:{port}/v3/"
    token = None
    expiry = 0

    def call(path, data, authorization=None):
        headers = {"Content-Type": "application/json"}
        if authorization:
            headers["Authorization"] = authorization
        request = Request(endpoint + path, json.dumps(data).encode(), headers)
        with http.open(request, timeout=2) as response:
            result = json.loads(response.read(1048576))
        if result["header"]["cluster_id"] != cluster_id:
            raise ValueError("wrong etcd cluster")
        return result

    def txn(body):
        nonlocal token, expiry
        if identity and (not token or time.monotonic() >= expiry):
            credentials = Path(os.environ["CREDENTIALS_DIRECTORY"])
            password = (credentials / "dcs_password").read_text().strip()
            if not password:
                raise PermissionError("missing DCS credentials")
            token = call("auth/authenticate", {"name": identity, "password": password})["token"]
            if not token:
                raise PermissionError("invalid DCS credentials")
            expiry = time.monotonic() + 120
        try:
            return call("kv/txn", body, token)
        except HTTPError:
            # Do not replay a possibly committed transaction after a lost reply.
            token = None
            raise

    return txn


def production():
    cfg = policy()
    node, scope, system = cfg["node"], cfg["scope"], cfg["system"]
    members = {name: Instance(**spec) for name, spec in cfg["members"].items()}
    if (node not in members or not re.fullmatch(r"[0-9]+", system)
            or not all(re.fullmatch("[a-zA-Z0-9_-]+", n) for n in [scope, *members])
            or len(members) != 3 or len({(m.provider, m.number) for m in members.values()}) != 3
            or not set(cfg["candidates"]) < members.keys()):
        raise ValueError("invalid inventory")
    credentials = Path(os.environ["CREDENTIALS_DIRECTORY"])
    txn = etcd_client(credentials, cfg["cluster_id"], identity="xz-broker-" + node)
    election = Election(txn, scope, system, members)

    broker = Broker(election, node, ControlPlane(credentials), None,
                    pwd.getpwnam(cfg["postgres_user"]).pw_uid, 0, cfg["candidates"], blockers=inspect_host,
                    route_uid=pwd.getpwnam("xz-route").pw_uid, local_config=cfg)
    broker.serve(grp.getgrnam("xz-fencing").gr_gid)


if __name__ == "__main__":
    production()
