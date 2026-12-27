import contextlib
import tempfile
import time
import unittest
from unittest.mock import Mock, patch

from test_trio_traffic import Router
from traffic import Throttled, Unhealthy, Unsafe
from trio_manifest import AUX, HOSTS, MAIN, key, validate
from trio_release import Controller, DEFERRED, tick
from release import LockBusy
from trio_node import Agent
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

    def test_verified_snapshot_precedes_first_warm(self):
        self.open()
        mandatory = dict(self.release, mandatory=True)
        self.runop("enqueue", mandatory)
        proof = dict(at=int(time.time()), nonce="d" * 32)
        receipt = dict(drill=False, release=key(mandatory), proof=proof, sha=mandatory["sha"], sha256="b" * 64)
        primary = self.routers[MAIN[0]]
        primary.snapshot = Mock(return_value=receipt)
        actions = []

        def artifact_action(op, _item):
            if op == "warm":
                self.assertEqual(self.read()["snapshot_receipts"][proof["nonce"]], receipt)
                actions.append(op)
            return "d" * 64 if op == "archive" else True

        for node in self.routers.values():
            node.artifact.side_effect = artifact_action
        with patch("trio_snapshot.watermark", return_value=proof), patch("trio_snapshot.confirm", return_value=True):
            self.runop("tick")
        primary.snapshot.assert_called_once_with(mandatory, proof, drill=False)
        self.assertEqual(actions, ["warm"] * 3)
        self.assertEqual(self.read()["live"], mandatory)
        self.assertEqual(self.read()["snapshots"][mandatory["sha"]], receipt["sha256"])

    def test_drill_never_consumes_an_approval_or_advances_a_queue(self):
        self.open()
        before = self.read()
        proof = dict(at=int(time.time()), nonce="e" * 32)
        receipt = dict(drill=True, release=key(self.source), proof=proof, sha=self.source["sha"], sha256="f" * 64)
        primary = self.routers[MAIN[0]]
        primary.snapshot = Mock(return_value=receipt)
        with patch("trio_snapshot.watermark", return_value=proof), patch("trio_snapshot.confirm", return_value=True):
            self.assertEqual(self.runop("snapshot-drill"), receipt)
            primary.snapshot.assert_called_once_with(self.source, proof, drill=True)
            self.assertEqual(self.read(), before)
            primary.snapshot.return_value = dict(receipt, drill=False)
            with self.assertRaises(Unsafe):
                self.runop("snapshot-drill")
        self.assertEqual(self.read(), before)

    def test_snapshot_rpc_requires_approved_migration_and_correct_host(self):
        call = dict(op="snapshot", id=key(self.source), proof={}, drill=False)
        with patch("trio_node.approved", return_value=self.source):
            for host in HOSTS:
                with self.assertRaises(Unsafe):
                    Agent(host).handle(call)
            with patch("trio_node.control", return_value=dict(active=22494, withdrawn=False)):
                with self.assertRaises(Unsafe):
                    Agent(MAIN[0]).handle(dict(call, drill=True))

    def test_idle_skew_defers_without_success_then_resets_or_freezes(self):
        self.open()
        marker = self.ctl.journal.root / "last-ok"
        edge = self.routers[MAIN[0]]
        skew = [MAIN[0]] * 8 + [MAIN[1]] * 2 + [AUX]
        edge.distributions = [skew] * 3
        with patch("sys.stderr") as log, patch.object(self.ctl, "drain") as drain:
            self.assertIs(tick(self.ctl), DEFERRED)
            drain.assert_not_called()
            self.assertIn("attempt=3", str(log.write.call_args_list))
            self.assertIn("'vps-contabo': 8", str(log.write.call_args_list))
        self.assertFalse(marker.exists())
        self.assertFalse(self.read()["frozen"])
        tick(self.ctl)
        before = marker.stat().st_ino
        edge.distributions = [[MAIN[0]] * 7 + [MAIN[1]] * 4] * 9
        for _ in range(2):
            self.assertIs(tick(self.ctl), DEFERRED)
            self.assertFalse(self.read()["frozen"])
        with self.assertRaisesRegex(Unsafe, "converge"):
            tick(self.ctl)
        self.assertTrue(self.read()["frozen"])
        self.assertEqual(marker.stat().st_ino, before)
        tick(self.ctl)
        self.assertTrue(self.read()["frozen"])
        self.runop("resume")
        edge.distributions = [skew] * 3
        self.assertIs(tick(self.ctl), DEFERRED)

    def test_skew_cannot_hide_second_ingress_failure(self):
        self.open()
        self.routers[MAIN[0]].distributions = [[MAIN[0]] * 11] * 3
        self.routers[MAIN[1]].corrupt = lambda seen: seen.pop()
        with self.assertRaisesRegex(Unsafe, "missing ingress response"):
            tick(self.ctl)
        self.assertTrue(self.read()["frozen"])

    def test_pending_release_requires_exact_weights(self):
        self.open()
        self.runop("enqueue", self.release)
        self.routers[MAIN[1]].distributions = [[MAIN[0]] * 11] * 3
        with self.assertRaisesRegex(Unsafe, "converge"):
            tick(self.ctl)
        self.assertTrue(self.read()["frozen"])
        self.assertEqual(self.read()["live"], self.source)
        self.assertEqual(self.read()["pending"], self.release)

    def test_matching_timestamp_and_revision_written_only_after_successful_tick(self):
        self.open()
        marker = self.ctl.journal.root / "last-ok"
        self.assertFalse(marker.exists())
        tick(self.ctl)
        stamp, sha = marker.read_text().split()
        self.assertGreater(int(stamp), 0)
        self.assertEqual(sha, self.source["sha"])
        self.assertEqual(marker.stat().st_mode & 0o777, 0o600)
        before = marker.stat().st_ino
        self.routers[AUX].check.side_effect = Throttled()
        with self.assertRaises(Throttled):
            tick(self.ctl)
        self.assertEqual(marker.stat().st_ino, before)
        self.runop("freeze")
        tick(self.ctl)
        self.assertEqual(marker.stat().st_ino, before)

    def test_contention_retry_tracks_the_current_peer_and_resets_on_success(self):
        self.open()
        with patch.object(self.fleet, "locks", side_effect=[LockBusy(AUX), LockBusy("vps-contabo")]):
            for code in (50, 52):
                with self.assertRaises(SystemExit) as error:
                    tick(self.ctl)
                self.assertEqual(error.exception.code, code)
        tick(self.ctl)
        with patch.object(self.fleet, "locks", side_effect=LockBusy("vps")):
            with self.assertRaises(SystemExit) as error:
                tick(self.ctl)
            self.assertEqual(error.exception.code, 50)

    def test_manual_snapshot_requires_freeze_and_rejects_changed_retry(self):
        self.open()
        mandatory = dict(self.release, mandatory=True)
        baseline = self.read()
        with self.assertRaises(Unsafe):
            self.runop("snapshot", mandatory)
        self.assertEqual(baseline, self.read())
        self.runop("freeze")
        proof = dict(at=int(time.time()), nonce="e" * 32)
        receipt = dict(drill=False, release=key(mandatory), proof=proof, sha=mandatory["sha"], sha256="f" * 64)
        self.routers[MAIN[0]].snapshot = Mock(side_effect=[receipt, dict(receipt, sha256="a" * 64)])
        with patch("trio_snapshot.watermark", return_value=proof) as mark, patch(
                "trio_snapshot.confirm", return_value=True):
            self.assertEqual(self.runop("snapshot", mandatory), receipt)
            with self.assertRaises(Unsafe):
                self.runop("snapshot", mandatory)
            mark.assert_called_once()
        state = self.read()
        self.assertEqual(state["snapshot_receipts"][proof["nonce"]], receipt)
        self.assertTrue(state["frozen"])
        self.assertIsNone(state["running"])
        self.assertIn("mandatory snapshot failed " + mandatory["sha"], [event for _, event in state["events"]])
