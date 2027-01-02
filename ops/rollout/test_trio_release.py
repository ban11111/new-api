import contextlib
import json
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
from trio_fleet import Fleet, Peer
import trio_network as network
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
    def test_paired_jobs_require_matching_proofs_and_stable_writer(self):
        c = self.ctl
        c.state = {"ha_checkpoint": {"session": "a"*32}}
        peers = {name: Mock() for name in MAIN}
        proof = dict(writer=MAIN[0], identity="42|3|10", session="a"*32, pair="d"*64)
        for peer in peers.values():
            peer.call.return_value = proof
        with patch("trio_stage.database_writer", return_value=MAIN[0]) as writer:
            self.assertTrue(c.verify_jobs(peers, self.source))
            for k in proof:
                peers[MAIN[1]].call.return_value = dict(proof, **{k: "other"})
                with self.assertRaises(Unsafe):
                    c.verify_jobs(peers, self.source)
            peers[MAIN[1]].call.return_value = proof
            writer.side_effect = MAIN
            with self.assertRaises(Unsafe):
                c.verify_jobs(peers, self.source)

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
        self.fleet.shortages.return_value = []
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

    def test_legacy_node_and_configuration_loss_before_restore_block_admission(self):
        name = MAIN[0]
        peer = Peer(name)
        node = Agent(name)
        item = dict(self.source, port=self.source["ports"][name])
        with patch.object(peer, "call", return_value=True):
            with self.assertRaisesRegex(Unsafe, "peer did not verify"):
                peer.check(item)
        with patch("trio_node.approved", side_effect=self.available.__getitem__), \
                patch.object(peer, "call", side_effect=lambda op, **kw: node.handle(dict(op=op, **kw))), \
                patch("trio_node.stage.check", return_value=True) as check, \
                patch("trio_node.control", return_value={"active": item["port"], "withdrawn": True}) as route:
            peer.check(item)
            check.side_effect = Unsafe("inventory-enabled missing")
            with self.assertRaisesRegex(Unsafe, "inventory-enabled"):
                node.route("restore", {"from": item["port"]})
            route.assert_called_once_with(node.socket)

    def test_invalid_worker_prevents_even_the_first_web_withdrawal(self):
        self.open()
        dest = dict(self.release, jobs=dict(self.release["jobs"], worker=self.release["sha"]))
        self.available[key(dest)] = dest
        for node in self.routers.values():
            node.actions.clear()
        self.jobs.preflight.side_effect = Unsafe("missing inventory-sources.json")
        self.runop("enqueue", dest)
        with self.assertRaisesRegex(Unsafe, "inventory-sources"):
            self.runop("tick")
        self.assertTrue(self.read()["frozen"])
        self.assertEqual(self.read()["live"], self.source)
        self.assertTrue(all(not node.actions for node in self.routers.values()))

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

    def test_catalog_change_requires_a_matching_worker_before_queueing(self):
        self.open()
        candidate = dict(self.release, billing_sha256="d" * 64)
        self.available[key(candidate)] = candidate
        with self.assertRaisesRegex(Unsafe, "new worker"):
            self.runop("enqueue", candidate)
        self.assertIsNone(self.read()["pending"])
        candidate = dict(candidate, jobs=dict(candidate["jobs"], worker=candidate["sha"]))
        self.available[key(candidate)] = candidate
        self.runop("enqueue", candidate)
        self.assertEqual(self.read()["pending"], candidate)

    def test_capacity_thresholds_and_offline_reserve(self):
        root = self.ctl.journal.root.resolve()
        limits = dict(cpu_milli=1000, memory_mb=1200, disk_mb=2048, ports=4)
        policy = dict(nodes={name: limits for name in HOSTS}, offline_reserve=dict(sql=18, redis=12),
                      reserve=dict(sql=14, redis=50), budget=dict(sql=94, redis=500))
        path = root / "capacity.json"
        path.touch(mode=0o600)
        path.write_text(json.dumps(policy))
        nodes = {name: Mock() for name in MAIN}
        for node in nodes.values():
            node.artifact.return_value = dict(limits, sql=31, redis=219)
        fleet = Fleet(root)
        self.assertEqual(fleet.shortages(nodes, self.release), [])
        nodes[MAIN[0]].artifact.return_value.update(cpu_milli=-50, memory_mb=900, sql=32)
        nodes[MAIN[1]].artifact.return_value.update(disk_mb=1000, ports=3, redis=220)
        rows = fleet.shortages(nodes, self.release)
        self.assertEqual([(r["host"], r["resource"], r["actual"], r.get("minimum", r.get("maximum")))
                          for r in rows], [(MAIN[0], "cpu_milli", -50, 1000), (MAIN[0], "memory_mb", 900, 1200),
                                           (MAIN[1], "disk_mb", 1000, 2048), (MAIN[1], "ports", 3, 4),
                                           ("cluster", "sql", 95, 94), ("cluster", "redis", 501, 500)])
        self.assertTrue(rows[-1]["offline_aux"])
        self.assertEqual(rows[-1]["nodes"][AUX], 12)

    def test_capacity_freeze_keeps_rehearsal_evidence(self):
        self.fleet.shortages.return_value = [dict(host=AUX, resource="ports", actual=2, minimum=4)]
        with self.assertRaisesRegex(Unsafe, "insufficient reserve"):
            self.runop("trial", self.trial)
        state = self.read()
        self.assertTrue(state["frozen"])
        sample = state["capacity_history"][-1]
        self.assertEqual(sample["operation"], "trial")
        self.assertEqual(state["events"][sample["event"]][1], "frozen Unsafe")

    def test_capacity_wait_different_build_rollback_and_ambiguous_probe(self):
        self.open()
        self.runop("enqueue", self.release)
        failure = dict(host=AUX, resource="cpu_milli", actual=-10, minimum=2000)
        self.fleet.shortages.return_value = [failure]
        self.runop("tick")
        first = self.read()
        self.assertEqual(first["pending"], self.release)
        failure["actual"] = 1500
        self.runop("tick")
        state = self.read()
        self.assertEqual(state["events"], first["events"])
        self.assertEqual([r["shortages"][0]["actual"] for r in state["capacity_history"]], [-10, 1500])
        self.assertEqual(state["capacity_history"][-1]["event"], len(state["events"]) - 1)
        self.fleet.shortages.return_value = []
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

    def monitor(self):
        self.open()
        root = self.ctl.journal.root.resolve()
        self.ctl.journal.root = root
        (root / "network.enabled").touch()
        self.samples = {h: dict(host=h, at=int(time.time()), healthy=0, down=3, recent={},
                                links={n: {"mesh": {"bad": 0}} for n in MAIN if n != h}) for h in HOSTS}
        self.sample_path = root / "network.json"
        network.write(self.sample_path, self.samples[MAIN[1]])
        for h, node in self.routers.items():
            node.call = Mock(return_value=self.samples[h])
        def fence(edge, value):
            edge.blocked.return_value = value
            edge.peers = {k: n for k, n in self.routers.items() if not value or k != AUX}
        for h in MAIN:
            self.routers[h].fence = lambda state, n=self.routers[h]: fence(n, state)

    def stable(self):
        for row in self.samples.values():
            row.update(at=int(time.time()), healthy=300, down=0)
        network.write(self.sample_path, self.samples[MAIN[1]])
        s = self.read()
        s["auto_aux"] = int(time.time()) - 301
        self.ctl.journal.write(s, "elapsed")

    def test_two_witnesses_and_uninterrupted_recovery(self):
        self.monitor()
        other = self.samples[MAIN[0]]
        other["down"] = 2
        self.runop("network")
        self.assertFalse(self.read()["behind"])
        other.update(down=3, at=int(time.time()) - 90)
        self.runop("network")
        self.assertFalse(self.read()["behind"])
        other["at"] = int(time.time())
        self.runop("network")
        self.assertEqual(self.read()["behind"], self.source)
        self.assertEqual(self.read()["proof"][MAIN[0]], {MAIN[0]: 7, MAIN[1]: 3})
        self.stable()
        self.samples[AUX]["healthy"] = 299
        self.runop("network")
        self.assertTrue(all(self.routers[h].blocked() for h in MAIN))
        self.samples[AUX]["healthy"] = 300
        self.runop("network")
        self.assertFalse(self.read()["behind"])
        self.assertEqual(self.read()["proof"][MAIN[1]], WEIGHTS)

    def test_rejoin_failure_closes_both_ingresses(self):
        self.monitor()
        self.runop("network")
        self.stable()
        with patch("trio_network.ready", side_effect=[True, True, False]):
            with self.assertRaises(Unsafe):
                self.runop("network")
        self.assertTrue(self.read()["frozen"])
        self.assertTrue(all(self.routers[h].blocked() for h in MAIN))

    def test_no_automation_on_manual_or_interrupted_release(self):
        self.monitor()
        self.runop("isolate-aux")
        self.runop("network")
        self.assertNotIn("auto_aux", self.read())
        self.assertTrue(self.read()["behind"])
        s = self.read()
        s.update(running={"mode": "forward"}, behind=None)
        self.ctl.journal.write(s, "in progress")
        self.runop("network")
        self.assertIsNone(self.read()["behind"])

    def test_offline_signed_successor_then_automatic_rejoin(self):
        self.monitor()
        self.runop("network")
        self.routers[MAIN[0]].distributions = [[MAIN[0]] * 8 + [MAIN[1]] * 2] * 3
        self.assertIs(tick(self.ctl), DEFERRED)
        self.assertFalse(self.read()["frozen"])
        self.assertFalse((self.ctl.journal.root / "last-ok").exists())
        with patch("trio_offline.permit", side_effect=Unsafe("bad signature")):
            with self.assertRaises(Unsafe):
                self.runop("enqueue-offline", self.release)
        self.assertFalse(self.read()["pending"])
        with patch("trio_offline.permit"):
            self.runop("enqueue-offline", self.release)
        self.runop("tick")
        self.assertEqual(self.read()["live"], self.release)
        self.assertEqual(self[AUX], self.source["version"])
        self.stable()
        with patch("trio_offline.send") as transfer:
            self.runop("network")
            transfer.assert_called_once_with(self.routers[AUX], self.source, self.release)
        self.assertEqual(self[AUX], self.release["version"])
        self.assertIsNone(self.read()["behind"])
        self.assertNotIn("offline", self.read())

    def test_manual_isolation_skew_freeze_and_verified_pair_resume(self):
        self.monitor()
        self.runop("isolate-aux")
        edge = self.routers[MAIN[0]]
        skew = [MAIN[0]] * 8 + [MAIN[1]] * 2
        edge.distributions = [skew] * 6
        for _ in range(2):
            self.assertIs(tick(self.ctl), DEFERRED)
        tick(self.ctl)
        edge.distributions = [skew] * 9
        for _ in range(2):
            self.assertIs(tick(self.ctl), DEFERRED)
        with self.assertRaisesRegex(Unsafe, "converge"):
            tick(self.ctl)
        self.assertTrue(self.read()["frozen"])
        with self.assertRaises(Unsafe):
            self.runop("resume")
        edge.distributions = [skew] * 3
        with self.assertRaisesRegex(Unsafe, "converge"):
            self.runop("resume-isolated")
        link = self.samples[MAIN[1]]["links"][MAIN[0]]["mesh"]
        link["bad"] = 1
        with self.assertRaisesRegex(Unsafe, "primary link"):
            self.runop("resume-isolated")
        self.assertTrue(self.read()["frozen"])
        link["bad"] = 0
        self.runop("resume-isolated")
        self.assertFalse(self.read()["frozen"])
        self.assertTrue(all(self.routers[n].blocked() for n in MAIN))
        with patch("trio_offline.permit"):
            self.runop("enqueue-offline", self.release)
        tick(self.ctl)
        self.assertEqual([self[n] for n in MAIN], [self.release["version"]] * 2)
        self.assertEqual(self[AUX], self.source["version"])

    def test_auto_isolation_freeze_cannot_resume_as_manual_pair(self):
        self.monitor()
        self.runop("network")
        self.routers[MAIN[0]].distributions = [[MAIN[0]] * 8 + [MAIN[1]] * 2] * 9
        for _ in range(2):
            tick(self.ctl)
        with self.assertRaises(Unsafe):
            tick(self.ctl)
        with self.assertRaisesRegex(Unsafe, "manual isolation"):
            self.runop("resume-isolated")
        self.assertTrue(self.read()["frozen"])

    def test_isolation_cannot_defer_missing_primary(self):
        self.open()
        self.runop("isolate-aux")
        self.routers[MAIN[0]].distributions = [[MAIN[0]] * 10] * 3
        with self.assertRaisesRegex(Unsafe, "primary missing"):
            tick(self.ctl)
        self.assertTrue(self.read()["frozen"])

    def test_offline_pending_skew_blocks_both_switches(self):
        self.monitor()
        self.runop("isolate-aux")
        with patch("trio_offline.permit"):
            self.runop("enqueue-offline", self.release)
        self.routers[MAIN[1]].distributions = [[MAIN[0]] * 8 + [MAIN[1]] * 2] * 3
        with self.assertRaisesRegex(Unsafe, "converge"):
            tick(self.ctl)
        self.assertTrue(self.read()["frozen"])
        self.assertEqual(self.read()["pending"], self.release)
        self.assertEqual([self[n] for n in MAIN], [self.source["version"]] * 2)

    def test_weight_failure_during_drain_does_not_override_operator_freeze(self):
        self.monitor()
        self.runop("isolate-aux")
        self.runop("freeze")
        self.routers[MAIN[0]].distributions = [[MAIN[0]] * 8 + [MAIN[1]] * 2] * 3
        with self.assertRaisesRegex(Unsafe, "converge"):
            self.runop("drain")
        with self.assertRaisesRegex(Unsafe, "isolation history"):
            self.runop("resume-isolated")
        self.assertTrue(self.read()["frozen"])

    def test_frozen_network_samples_are_independent_of_release_and_peer_failure(self):
        self.monitor()
        self.runop("freeze")
        state = self.read()
        root = self.ctl.journal.root
        path = root / "peer-network.json"
        old = dict(self.samples[AUX], at=1)
        network.write(path, {AUX: old})
        self.routers[AUX].call.side_effect = LockBusy(AUX)
        tick(self.ctl)
        self.assertEqual(json.loads(path.read_text()), {MAIN[0]: self.samples[MAIN[0]], AUX: old})
        self.routers[AUX].call.side_effect = None
        self.routers[MAIN[0]].call.side_effect = ConnectionError()
        tick(self.ctl)
        self.assertEqual(json.loads(path.read_text())[AUX], self.samples[AUX])
        self.assertEqual(self.read(), state)
        self.assertFalse((root / "last-ok").exists())

    def test_isolated_frozen_poll_skips_aux_even_with_interrupted_transition(self):
        self.monitor()
        self.runop("isolate-aux")
        self.runop("freeze")
        self.routers[AUX].call.reset_mock()
        state = self.read()
        state["running"] = {"mode": "forward"}
        self.ctl.journal.write(state, "interrupted transition requires review")
        with self.assertRaisesRegex(Unsafe, "unresolved transition"):
            tick(self.ctl)
        path = self.ctl.journal.root / "peer-network.json"
        self.assertEqual(json.loads(path.read_text()), {MAIN[0]: self.samples[MAIN[0]]})
        self.routers[AUX].call.assert_not_called()
        self.assertEqual(self.read(), state)

    def test_loss_bursts_gap_and_reboot_reset_stability(self):
        def sample(row, stamp, lost=0, main=0, boot="same"):
            links = {h: dict(mesh=dict(lost=main if h in MAIN else lost, ms=1),
                             public=dict(lost=3, ms=None), handshake=10) for h in (MAIN[0], AUX)}
            return network.advance(row, MAIN[1], links, {"rx_packets": 0}, stamp, stamp, boot)
        row = {}
        for i in range(31):
            row = sample(row, 10*i)
        self.assertEqual(row["healthy"], 300)
        self.assertIn(AUX + "/public", row["warnings"])
        self.assertEqual(sample(row, 310, 1)["healthy"], 0)
        self.assertEqual(sample(row, 310, boot="new")["healthy"], 0)
        self.assertEqual(sample(row, 330)["healthy"], 0)
        for i in range(3):
            row = sample(row, 310 + 10*i, 3)
        self.assertEqual(row["down"], 3)
        self.assertEqual(sample(row, 340, 3, 1)["down"], 0)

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


class OfflineApprovalTest(unittest.TestCase):
    def test_exact_signed_payload_and_slot(self):
        import shutil
        import subprocess
        from pathlib import Path
        import trio_offline as offline

        old, new = artifact(0), artifact(2, "2")
        slot = dict(base=key(old), port=new["ports"][AUX], ip=new["ips"][AUX])
        offline.check_slot(old, new, slot)
        for change in (dict(mandatory=True), dict(billing_sha256="d"*64), dict(routes_sha256="d"*64)):
            with self.assertRaises(Unsafe):
                offline.check_slot(old, dict(new, **change), slot)
        with self.assertRaises(Unsafe):
            offline.check_slot(old, new, dict(slot, port=20001))
        if not shutil.which("ssh-keygen"):
            self.skipTest("requires OpenSSH")
        folder = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        private = folder / "key"
        allowed = folder / "signers"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", private], check=True)
        allowed.write_text("operator " + (folder / "key.pub").read_text())
        allowed.chmod(0o600)
        body = offline.payload(key(old), new, "a"*64, 1234)
        signature = subprocess.check_output(["ssh-keygen", "-Y", "sign", "-f", private, "-n",
                                             offline.NAMESPACE], input=body).decode()
        offline.verify(body, signature, allowed)
        for other in (offline.payload(key(old), new, "b"*64, 1234),
                      offline.payload(key(old), new, "a"*64, 1235),
                      offline.payload(key(old), artifact(3, "3"), "a"*64, 1234)):
            with self.assertRaises(Unsafe):
                offline.verify(other, signature, allowed)
