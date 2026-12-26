import contextlib
import tempfile
import unittest
from unittest.mock import Mock, patch

from test_trio_traffic import Router
from traffic import Throttled, Unhealthy, Unsafe
from trio_manifest import AUX, HOSTS, MAIN, key, validate
from trio_release import Controller
from trio_traffic import WEIGHTS


def artifact(offset, revision="1"):
    ports = {n: p + offset for n, p in zip(HOSTS, (22494, 22294, 22594))}
    return dict(schema=3, sha=revision * 40, version="v1.0.0-20261225-" + revision * 8,
                assets={"/static/app.js": revision * 64}, image="sha256:" + revision * 64,
                digest=revision * 64, compatible=["1" * 40], mandatory=False,
                jobs=dict(worker="1" * 40, reader="1" * 40), ports=ports,
                containers={n: f"xingzhi-release-{p}" for n, p in ports.items()},
                ips={n: prefix + str(i + offset) for n, prefix, i in zip(
                    HOSTS, ("172.31.44.", "172.22.0.", "172.30.43."), (48, 6, 20))})


class CoordinatorTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.source, self.trial, self.release = artifact(0), artifact(1), artifact(2, "2")
        self.available = {key(i): i for i in (self.source, self.trial, self.release)}
        for p in (patch("trio_release.time.sleep"), patch("trio_release.approved",
                  side_effect=self.available.__getitem__)):
            p.start()
            self.addCleanup(p.stop)
        self.fleet, self.jobs = Mock(), Mock()
        self.fleet.capacity.return_value = True
        self.fleet.locks = self.locks
        self.jobs.handoff.return_value = self.jobs.verify.return_value = True
        self.ctl = Controller(tmp.name, self.fleet, self.jobs)
        self.routers = {}
        self.versions = {p: item["version"] for item in self.available.values() for p in item["ports"].values()}
        for name in HOSTS:
            node = Router(name, self.routers, self)
            node.fence = lambda state, router=node: setattr(router.blocked, "return_value", state)
            node.fence(False)
            node.artifact = Mock(side_effect=lambda op, item: "d" * 64 if op == "archive" else True)
            node.retention = Mock(return_value=True)
            self.routers[name] = node
        self.runop = self.ctl.run
        self.read = self.ctl.journal.read
        self.runop("initialize", self.source)

    def __getitem__(self, name):
        return self.versions[self.routers[name].port]

    @contextlib.contextmanager
    def locks(self, names):
        nodes = {n: self.routers[n] for n in names}
        for node in nodes.values():
            node.peers = nodes
        yield nodes

    def open(self):
        self.runop("trial", self.trial)
        self.runop("rollback")
        self.runop("drain")
        self.runop("resume")

    def test_thaw_only_after_full_reversal_and_verified_epoch(self):
        for operation, args in (("trial", (self.trial,)), ("rollback", ()), ("drain", ())):
            with self.assertRaises(Unsafe):
                self.runop("resume")
            self.runop(operation, *args)
        self.runop("resume")
        state = self.read()
        self.assertFalse(state["frozen"])
        self.assertEqual(state["live"], self.source)
        self.assertEqual([h["mode"] for h in state["history"]], ["trial", "rollback"])
        for h in state["history"]:
            self.assertEqual([r["node"] for r in h["receipts"]], list(HOSTS))
            for r in h["receipts"]:
                self.assertEqual(r["restored"], {n: WEIGHTS for n in MAIN})
                self.assertTrue(all(p[r["node"]] == 0 for p in r["withdrawal"].values()))

    def test_lost_switch_ack_needs_operator_reconciliation(self):
        self.routers["vps"].lose_ack = True
        with self.assertRaises(ConnectionError):
            self.runop("trial", self.trial)
        self.assertTrue(self.read()["frozen"])
        self.assertTrue(self.routers["vps"].withdrawn)
        with self.assertRaises(Unsafe):
            self.runop("tick")
        self.routers["vps"].lose_ack = False
        self.runop("recover")
        self.assertEqual(self.read()["live"], self.source)
        self.assertIsNone(self.read()["running"])
        self.assertFalse(self.routers["vps"].withdrawn)
        with self.assertRaises(Unsafe):
            self.runop("resume")

    def test_manifest_and_rehearsal_cannot_change_service_or_owner(self):
        for field, new in (("port", 22000), ("jobs", {}), ("ips", dict(self.source["ips"], vps="172.22.0.5"))):
            with self.assertRaises(Unsafe):
                validate(dict(self.source, **{field: new}))
        with self.assertRaises(Unsafe):
            self.runop("trial", self.release)
        self.assertIsNone(self.read()["running"])

    def test_capacity_wait_different_build_rollback_and_ambiguous_probe(self):
        self.open()
        self.runop("enqueue", self.release)
        self.fleet.capacity.return_value = False
        self.runop("tick")
        self.assertEqual(self.read()["pending"], self.release)
        self.fleet.capacity.return_value = True
        self.runop("tick")
        self.assertEqual(self.read()["live"], self.release)
        self.runop("tick")
        self.assertEqual(self.read()["rollback_verified"], key(self.release))
        node = self.routers[AUX]
        node.check.side_effect = Throttled()
        with self.assertRaises(Throttled):
            self.runop("tick")
        self.assertFalse(self.read()["frozen"])
        def failed_generation(item):
            if item["sha"] == self.release["sha"]:
                raise Unhealthy(AUX)
        node.check.side_effect = failed_generation
        self.runop("tick")
        state = self.read()
        self.assertTrue(state["frozen"])
        self.assertEqual(state["live"], self.trial)
        self.assertEqual(state["history"][-1]["receipts"][0]["node"], AUX)
        self.runop("drain")
        self.runop("resume")
        self.assertFalse(self.read()["frozen"])

    def test_paired_rollout_and_catchup_before_restore(self):
        self.open()
        self.runop("isolate-aux")
        self.runop("enqueue", self.release)
        self.runop("tick")
        self.assertEqual(self.read()["behind"], self.source)
        self.assertEqual(self[AUX], self.source["version"])
        def fence(edge, state):
            edge.blocked.return_value = state
            edge.peers = {k: n for k, n in self.routers.items() if not state or k != AUX}
        for n in MAIN:
            self.routers[n].fence = lambda state, edge=self.routers[n]: fence(edge, state)
        self.runop("rejoin")
        self.assertIsNone(self.read()["behind"])
        self.assertEqual(self[AUX], self.release["version"])
        self.assertFalse(any(self.routers[n].blocked() for n in MAIN))

    def test_snapshot_failure_never_changes_an_active_generation(self):
        self.open()
        mandatory = dict(self.release, mandatory=True)
        self.runop("enqueue", mandatory)
        with patch("trio_release.migration_snapshot", side_effect=Unsafe("incomplete snapshot")):
            with self.assertRaises(Unsafe):
                self.runop("tick")
        self.assertTrue(self.read()["frozen"])
        self.assertEqual(self.read()["pending"], mandatory)
        self.assertEqual(self.read()["live"], self.source)
        self.assertIsNone(self.read()["running"])
