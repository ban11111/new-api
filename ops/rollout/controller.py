"""Single-writer release journal. The private directory belongs to the operator."""

import contextlib
import fcntl
import functools
import json
import os
import re
import tempfile
import time
from pathlib import Path

from traffic import Throttled, Traffic, Unhealthy, Unsafe


def require(condition, reason):
    if not condition:
        raise Unsafe(reason)


def validate(release):
    require(isinstance(release.get("mandatory", False), bool), "invalid mandatory flag")
    sha = release["sha"]
    require(re.fullmatch("[0-9a-f]{40}", sha), "invalid revision")
    require(
        re.fullmatch(r"v\d+\.\d+\.\d+-\d{8}-" + sha[:8], release["version"]),
        "invalid version",
    )
    require(re.fullmatch("[0-9a-f]{64}", release["digest"]), "invalid checksum")
    require(
        len(release["ports"]) == 2
        and release["ports"][0] != release["ports"][1]
        and all(isinstance(p, int) and 20000 <= p <= 29999 for p in release["ports"]),
        "invalid generation ports",
    )
    require(
        isinstance(release["compatible"], list)
        and all(re.fullmatch("[a-f0-9]{40}", sha) for sha in release["compatible"]),
        "invalid compatibility list",
    )
    require(bool(release["assets"]), "no static checksums")
    for path, digest in release["assets"].items():
        require(
            re.fullmatch(r"/static/[A-Za-z0-9_./-]+", path)
            and ".." not in path
            and "//" not in path
            and re.fullmatch("[a-f0-9]{64}", digest),
            "invalid asset",
        )


def target(release, index):
    return dict(release, port=release["ports"][index])


class Journal:
    def __init__(self, root):
        self.root = Path(root)
        require(
            self.root.is_dir() and self.root.stat().st_mode & 0o077 == 0,
            "private release directory required",
        )
        self.path = self.root / "journal.json"

    @contextlib.contextmanager
    def lock(self):
        with (self.root / "lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            yield

    def read(self):
        return json.loads(self.path.read_text())

    def write(self, state, event):
        state["events"].append([int(time.time()), event])
        self.persist(state)

    def persist(self, state):
        with tempfile.NamedTemporaryFile(mode="w", dir=self.root, delete=False) as file:
            json.dump(state, file)
            file.flush()
            os.fsync(file.fileno())
        os.replace(file.name, self.path)
        fd = os.open(self.root, os.O_RDONLY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)

    def initialize(self, live):
        validate(live)
        with self.lock():
            require(not self.path.exists(), "already initialized")
            self.write(
                {
                    "live": live,
                    "pending": None,
                    "running": None,
                    "frozen": False,
                    "previous": None,
                    "retired": [],
                    "events": [],
                },
                "baseline " + live["sha"],
            )

    def enqueue(self, release, ancestor):
        validate(release)
        require(not release.get("baseline"), "cannot queue bootstrap generation")
        with self.lock():
            state = self.read()
            for key in ("live", "running", "pending"):
                item = state[key]
                if item and item["sha"] == release["sha"]:
                    require(item == release, "immutable release changed")
                    return
            base = state["pending"] or state["running"] or state["live"]
            require(ancestor(base["sha"], release["sha"]), "non-cumulative revision")
            if state["pending"]:
                require(
                    not base.get("mandatory"), "required migration cannot be skipped"
                )
                state["events"].append([int(time.time()), "superseded " + base["sha"]])
            state["pending"] = release
            self.write(state, "queued " + release["sha"])


def capacity(samples, policy):
    # Account for each resident process, even when its pool is currently idle.
    # Shared services must have room for both candidates and non-gateway users.
    require(len(samples) == 2, "missing capacity data")
    for node, limits in zip(samples, policy["nodes"], strict=True):
        for key in ("cpu_milli", "memory_mb", "disk_mb", "ports"):
            if node[key] < limits[key]:
                return False
    for key in ("sql", "redis"):
        used = sum(node[key] for node in samples)
        if used + policy["reserve"][key] > policy["budget"][key]:
            return False
    return True


class Controller:
    def __init__(self, journal, fleet):
        self.journal = journal
        self.fleet = fleet
        self.traffic = Traffic(fleet.nodes)

    def verify(self, release):
        for i, node in enumerate(self.fleet.nodes):
            route = node.control()
            require(
                route["active"] == release["ports"][i] and not route["withdrawn"],
                "live route changed",
            )
            node.check(target(release, i))
        self.traffic.wait([release["version"]] * 2)

    def change(self, source, dest, *, reverting=False):
        versions = []
        for i, node in enumerate(self.fleet.nodes):
            active = node.control()["active"]
            require(
                active in (source["ports"][i], dest["ports"][i]), "unknown generation"
            )
            versions.append((dest if active == dest["ports"][i] else source)["version"])
        locked = reverting or dest["version"] in versions
        for i, node in enumerate(self.fleet.nodes):
            self.fleet.guard(dest, latest=not locked)
            route = node.control()
            if route["active"] != dest["ports"][i] or route["withdrawn"]:
                confirm = functools.partial(self.fleet.guard, dest, latest=not locked)

                self.traffic.switch(
                    i, source["ports"][i], target(dest, i), versions, confirm
                )
                locked = True
            node.check(target(dest, i))
            self.journal.write(self.state, f"verified node {i} " + dest["sha"])
        self.verify(dest)

    def rollback(self, failed, safe):
        require(safe is not None, "no previous verified release")
        require(
            safe["sha"] in failed["compatible"], "unverified rollback compatibility"
        )
        self.fleet.guard(safe)
        require(self.fleet.available(safe), "fallback capacity insufficient")
        for i, node in enumerate(self.fleet.nodes):
            node.warm(target(safe, i))
            node.check(target(safe, i))
        self.change(failed, safe, reverting=True)
        self.state.setdefault("retirement", {}).pop(safe["sha"], None)
        state = self.state
        state["retired"] = [r for r in state["retired"] if r != safe] + [failed]
        state.update(live=safe, running=None, previous=None)
        self.journal.write(state, "rolled back " + failed["sha"])
        self.fleet.alert("rollback verified", state)

    def tick(self):
        with self.journal.lock():
            state = self.state = self.journal.read()
            if state["frozen"]:
                return
            try:
                self.advance()
            except Exception as error:
                # A read-only check cannot have changed traffic. Propagate
                # failure without writing a successful receipt or freezing.
                if isinstance(error, Throttled) and not state["running"]:
                    raise
                state["frozen"] = True
                self.journal.write(state, "frozen " + type(error).__name__)
                self.fleet.alert("manual review required", state)
                raise

    def advance(self):
        state = self.state
        live = state["live"]
        candidate = state["running"]
        if not candidate:
            try:
                self.verify(live)
            except Unhealthy:
                self.fault(live, state["previous"])
                return
            # Retain immutable stopped containers so an idle fallback can be warmed again.
            for release in list(state["retired"]):
                retired = state.setdefault("retirement", {}).setdefault(
                    release["sha"], []
                )
                for i, node in enumerate(self.fleet.nodes):
                    if i not in retired and node.retire(target(release, i)):
                        retired.append(i)
                        self.journal.write(state, f"retired node {i} " + release["sha"])
                if len(retired) == 2:
                    state["retired"].remove(release)
                    if release != state["previous"] and not release.get("baseline"):
                        state.setdefault("obsolete", {})[release["sha"]] = release
                    self.journal.write(state, "retired " + release["sha"])
            candidate = state["pending"]
            if not candidate:
                return
            self.fleet.guard(candidate, latest=True)
            for resident in [live, *state["retired"]]:
                require(
                    resident["sha"] in candidate["compatible"],
                    "compatibility not verified",
                )
                require(
                    all(
                        a != b
                        for a, b in zip(
                            resident["ports"], candidate["ports"], strict=True
                        )
                    ),
                    "generation port already reserved",
                )
            if not self.fleet.available(candidate):
                if state["events"][-1][1] != "waiting for capacity":
                    self.journal.write(state, "waiting for capacity")
                    self.fleet.alert("waiting for capacity", state)
                return
            if candidate.get("mandatory"):
                self.fleet.snapshot(candidate["sha"])
            for i, node in enumerate(self.fleet.nodes):
                node.warm(target(candidate, i))
                node.check(target(candidate, i))
                node.publish(target(candidate, i))
            self.fleet.guard(candidate, latest=True)
            state.update(running=candidate, pending=None)
            self.journal.write(state, "prepared " + candidate["sha"])
        try:
            self.change(live, candidate)
        except Unhealthy:
            self.fault(candidate, live)
            return
        previous = state["previous"]
        if previous and not previous.get("baseline"):
            state.setdefault("obsolete", {})[previous["sha"]] = previous
        # A previously failed release can be staged again after recovery.
        state.get("obsolete", {}).pop(candidate["sha"], None)
        state.pop("retention_verified", None)
        state["retired"].append(live)
        state.update(previous=live, live=candidate, running=None)
        self.journal.write(state, "live " + candidate["sha"])

    def fault(self, failed, safe):
        self.state["frozen"] = True
        self.journal.write(self.state, "fault " + failed["sha"])
        self.fleet.alert("health failure", self.state)
        self.rollback(failed, safe)
