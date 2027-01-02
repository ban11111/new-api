"""Read-only inventory plus a separate, one-shot power transport."""

import json
import os
import stat
import uuid
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import urlencode
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener


@dataclass(frozen=True)
class Instance:
    provider: str
    number: int
    name: str
    ip: str

    def state(self, obj):
        if obj["name"] != self.name:
            raise ValueError("wrong hostname")
        if self.provider == "orange":
            if obj["id"] != self.number or not any(i["ip"] == self.ip for i in obj["ips"]):
                raise ValueError("wrong OrangeVPS resource")
            if obj["is_processing"] is not False or obj["status"] != obj["real_status"]:
                return "unknown"
            return {"started": "running", "stopped": "stopped"}.get(obj["real_status"], "unknown")
        if self.provider != "contabo" or obj["instanceId"] != self.number or obj["ipConfig"]["v4"]["ip"] != self.ip:
            raise ValueError("wrong Contabo resource")
        return obj["status"] if obj["status"] in ("running", "stopped") else "unknown"


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


class ControlPlane:
    def __init__(self, directory):
        self.directory = Path(directory)
        self.http = build_opener(ProxyHandler({}), NoRedirect())

    def secret(self, name):
        path = self.directory / name
        for item in (self.directory, path):
            info = item.lstat()
            if stat.S_ISLNK(info.st_mode) or info.st_uid != os.geteuid() or info.st_mode & 0o077:
                raise PermissionError("private local config required")
        return path.read_text().strip("\r\n")

    def request(self, url, token=None, form=None):
        headers = {"User-Agent": "Starlace-Status/1.0", "Accept": "application/json",
                   "x-request-id": str(uuid.uuid4()), "Cache-Control": "no-cache"}
        if token:
            headers["Authorization"] = "Bearer " + token
        req = Request(url, headers=headers, data=urlencode(form).encode() if form else None)
        with self.http.open(req, timeout=6) as response:
            if response.status != 200 or int(response.headers.get("Age", "0")):
                raise ValueError("unverified response")
            return json.loads(response.read(1048576))

    def _inspect(self, target):
        if type(target.number) is not int or target.number <= 0:
            raise ValueError("invalid instance")
        if target.provider == "orange":
            base = "https://control.orangevps.com/api/v1/"
            token = self.secret("orange_token")
            user = self.request(base + "account", token)["data"]
            server = self.request(base + "servers/" + str(target.number), token)["data"]
            authorized = (server["user"]["id"] == user["id"] and server["project"]["is_owner"] is True
                          and any(p["name"] == "power off servers" for r in user["roles"] for p in r["permissions"]))
        elif target.provider == "contabo":
            base = "https://api.contabo.com/v1/"
            form = {k: self.secret("contabo_" + k) for k in ("client_id", "client_secret", "username", "password")}
            form["grant_type"] = "password"
            token = self.request("https://auth.contabo.com/auth/realms/contabo/protocol/openid-connect/token",
                                 form=form)["access_token"]
            users = self.request(base + "users", token)["data"]
            server, = self.request(base + "compute/instances/" + str(target.number), token)["data"]
            authorized = any(u["email"] == form["username"] and u["enabled"] is True and u["owner"] is True
                             and u["tenantId"] == server["tenantId"] and u["customerId"] == server["customerId"]
                             for u in users)
        else:
            raise ValueError("unsupported provider")
        return server, authorized, token


    def read(self, target):
        return self._inspect(target)[:2]


class PowerPlane(ControlPlane):
    """Used exclusively by the guarded broker, never the inventory CLI."""

    def stop_once(self, target, reserve):
        server, allowed, token = self._inspect(target)
        if not allowed or target.state(server) != "running":
            return
        urls = {
            "orange": f"https://control.orangevps.com/api/v1/servers/{target.number}/stop",
            "contabo": f"https://api.contabo.com/v1/compute/instances/{target.number}/actions/stop",
        }
        request_id = str(uuid.uuid4())
        body = b'{"force":true}' if target.provider == "orange" else b"{}"
        req = Request(urls[target.provider], data=body, method="POST", headers={
            "User-Agent": "Starlace-Status/1.0", "Content-Type": "application/json",
            "Accept": "application/json", "Authorization": "Bearer " + token, "x-request-id": request_id,
        })
        if not reserve(request_id):
            return
        # No redirects or retries. Even a successful response is not proof of power state.
        with self.http.open(req, timeout=3) as response:
            if response.status not in (200, 202, 204):
                raise ValueError("power request unresolved")


def confirmed(target, read, restart_inhibited):
    """A power observation alone cannot establish a persistent fence."""
    for _ in range(2):
        server, authorized = read(target)
        if not authorized or target.state(server) != "stopped" or not restart_inhibited(target):
            return False
    return True


if __name__ == "__main__":
    directory = Path.home() / ".config/starlace/fencing"
    api = ControlPlane(directory)
    for node, spec in json.loads((directory / "instances.json").read_text()).items():
        instance = Instance(**spec)
        try:
            obj, access = api.read(instance)
            # There is deliberately no production restart inhibitor in the audit.
            # Use the same decision path as Patroni without touching its DCS.
            allowed = confirmed(instance, lambda _: (obj, access), lambda _: False)
            print(node, instance.state(obj), "power access:", access, "fenced:", allowed)
        except Exception as error:
            raise SystemExit(f"{node} unavailable: {type(error).__name__}")
