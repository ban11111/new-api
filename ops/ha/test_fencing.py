"""Regression tests for the safety boundary. No external connections."""

import json
import unittest
import time
from unittest.mock import Mock, patch

from broker import Broker
from writer_proxy import production_backends
from controlled_start import replica_config
from fencing import Election, encode
from legacy_guard import LEGACY_UNITS, legacy_blockers
from providers import Instance, PowerPlane, confirmed


class PromotionTest(unittest.TestCase):
    def test_returning_candidate_requires_two_phases_and_fresh_lease(self):
        from requalify import advance, stable
        from traffic import Unsafe
        cfg = replica_config(dict(postgresql={}))
        arm = Mock(return_value=True)
        advance(cfg, "guard", False, arm, None)
        arm.assert_not_called()
        self.assertTrue(cfg["tags"]["nofailover"])
        for sync, allowed, fresh in [(False, True, True), (True, False, True), (True, True, False)]:
            with self.assertRaises(Unsafe):
                advance(cfg, "guard", sync, lambda: allowed, lambda: fresh)
            self.assertEqual(cfg["postgresql"]["pre_promote"], "/bin/false")
            self.assertTrue(cfg["tags"]["nofailover"])
        advance(cfg, "guard", True, arm, lambda: True)
        self.assertEqual(cfg["postgresql"]["pre_promote"], "guard")
        self.assertNotIn("nofailover", cfg["tags"])
        with self.assertRaises(Unsafe):
            advance(cfg, "guard", True, arm, lambda: True)
        arm.assert_called_once()
        previous = dict(since=5, last=65, sample={"lease": 3})
        self.assertTrue(stable(previous, {"lease": 3}, 85))
        self.assertFalse(stable(previous, {"lease": 4}, 85))
        self.assertFalse(stable(previous, {"lease": 3}, 130))

    def setUp(self):
        self.src = Instance("orange", 1, "old", "192.0.2.1")
        self.dst = Instance("contabo", 2, "next", "192.0.2.2")
        self.stopped = dict(name="old", id=1, ips=[{"ip": self.src.ip}], status="stopped",
                            real_status="stopped", is_processing=False)
        self.txn = Mock(side_effect=self.transaction)
        self.gate = Election(self.txn, "scope", "321", {"old": self.src, "next": self.dst})
        self.request = dict(scope="scope", candidate="next", nonce="a" * 64)
        self.records = {
            "leader": "next", "initialize": "321", "sync": '{"leader":"next"}',
            "config": json.dumps(dict(synchronous_mode=True, synchronous_mode_strict=True, check_timeline=True)),
            "boot-policy": json.dumps(self.gate.policy()),
            "last-writer": json.dumps(self.gate.record("old"))
        }
        self.rev = {encode(self.gate.prefix + k): str(i) for i, k in enumerate(self.records, 10)}
        self.member_lease = "12"
        self.read = Mock(return_value=(self.stopped, True))

    def transaction(self, body):
        if "compare" not in body:
            rows = []
            for op in body["success"]:
                key = op["request_range"]["key"]
                name, = [k for k in self.records if key == encode(self.gate.prefix + k)]
                row = dict(key=key, value=encode(self.records[name]), mod_revision=self.rev[key], lease="12")
                rows.append({"response_range": {"kvs": [row]}})
            return {"responses": rows}
        for check in body["compare"]:
            actual = self.rev.get(check["key"], "0")
            if actual != check.get("mod_revision", check.get("version")):
                return {"succeeded": False}
        for op in body["success"]:
            if "request_range" in op:
                continue
            self.rev[op["request_put"]["key"]] = "100"
        if "request_range" in body["success"][0]:
            row = {"value": encode('{"role":"primary","state":"running"}'), "lease": self.member_lease}
            return {"succeeded": True, "responses": [{"response_range": {"kvs": [row]}}]}
        return {"succeeded": True}

    def allow(self, hold=lambda _: True):
        return self.gate.authorize("next", self.request, self.read, hold)

    def test_once_only_after_two_fresh_witnesses(self):
        self.gate.members["aux"] = Instance("orange", 3, "aux", "192.0.2.3")
        self.records["power-enabled"] = self.records["boot-policy"] = json.dumps(self.gate.policy())
        revision = self.rev[encode(self.gate.prefix + "last-writer")]
        for node in ("next", "aux"):
            self.records["witness/" + node] = json.dumps(dict(
                observer=node, writer="old", revision=revision, samples=16, duration=46, observed=time.time()))
        for name in self.records:
            self.rev.setdefault(encode(self.gate.prefix + name), "100")
        self.read.return_value = (dict(self.stopped, status="started", real_status="started"), True)
        plane = PowerPlane("/nonexistent")
        plane._inspect = Mock(return_value=(*self.read.return_value, "lab-only"))
        plane.http = Mock()
        plane.http.open.side_effect = TimeoutError()

        def attempt():
            return self.gate.authorize("next", self.request, self.read, lambda _: True, budget=14, power=plane)

        for name in ("maintenance", "failover", "members/old"):
            with patch.dict(self.rev, {encode(self.gate.prefix + name): "99"}):
                self.assertFalse(attempt())
        with patch("fencing.time.time", return_value=time.time() + 10):
            self.assertFalse(attempt())
        plane.http.open.assert_not_called()
        with self.assertRaises(TimeoutError):
            attempt()
        self.assertFalse(attempt())
        plane.http.open.assert_called_once()
        req = plane.http.open.call_args.args[0]
        self.assertEqual(req.get_method(), "POST")
        self.assertIs(json.loads(req.data)["force"], True)
        self.assertEqual(req.full_url, "https://control.orangevps.com/api/v1/servers/1/stop")

    def test_contabo_request_is_gated_and_does_not_confirm_stop(self):
        plane = PowerPlane("/nonexistent")
        obj = dict(name="next", instanceId=2, ipConfig={"v4": {"ip": self.dst.ip}}, status="running")
        plane._inspect = Mock(return_value=(obj, True, "lab-only"))
        plane.http = Mock()
        plane.http.open.side_effect = TimeoutError()
        plane.stop_once(self.dst, lambda _: False)
        plane.http.open.assert_not_called()
        with self.assertRaises(TimeoutError):
            plane.stop_once(self.dst, lambda _: True)
        self.assertEqual(json.loads(plane.http.open.call_args.args[0].data), {})
        self.assertEqual(plane.http.open.call_args.args[0].full_url,
                         "https://api.contabo.com/v1/compute/instances/2/actions/stop")

    def test_boot_and_worker_do_not_trust_incomplete_promotion(self):
        for node in self.gate.members:
            for op in ("worker", "boot", "route", "source"):
                self.assertFalse(self.gate.permits(node, op))
        self.records["last-writer"] = json.dumps(self.gate.record("next"))
        self.assertFalse(self.gate.permits("next", "boot"))
        self.assertTrue(self.gate.permits("next", "worker"))
        self.assertTrue(self.gate.permits("old", "boot"))
        self.assertFalse(self.gate.permits("old", "worker"))
        self.assertFalse(self.gate.permits("next", "source"))
        self.assertTrue(self.gate.permits("next", "route"))
        self.assertFalse(self.gate.permits("old", "route"))
        self.assertEqual(self.gate.permits("old", "source"),
                         dict(leader="next", lease="12", revision=self.rev[encode(self.gate.prefix + "last-writer")]))
        self.member_lease = "11"
        self.assertFalse(self.gate.permits("next", "route"))
        self.assertFalse(self.gate.permits("old", "source"))
        self.assertFalse(self.gate.permits("old", "boot"))
        self.assertFalse(self.gate.permits("next", "worker"))
        self.records["boot-policy"] = "{}"
        with self.assertRaises(ValueError):
            self.gate.permits("old", "boot")

    def test_export_requires_one_term_and_matching_local_role(self):
        import backup_guard
        bk = Mock()
        bk.psql.return_value = []
        grant = dict(system="321", leader="vps", revision="2", lease="3")
        bk.cmd.return_value = b"321|1|999|t|f|f"
        original = bk.fresh_replica
        backup_guard.install(bk)
        with patch.object(backup_guard, "authorize", return_value=grant) as permit:
            bk.fresh_replica()
            original.assert_called_once()
            bk.cmd.return_value = b"321|2|999|f|t|t"
            permit.return_value = dict(grant, leader="vps-contabo", lease="4")
            with self.assertRaises(RuntimeError):
                bk.fresh_replica()
            backup_guard.install(bk)
            bk.fresh_replica()
            original.assert_called_once()
            for row in (b"321|2|999|f|t|f", b"321|2|999|t|t|t", b"322|2|999|f|t|t"):
                bk.cmd.return_value = row
                with self.assertRaises(RuntimeError):
                    bk.fresh_replica()

    def test_power_transport_requires_root_arm_and_unchanged_inventory(self):
        from providers import ControlPlane
        self.records["last-writer"] = json.dumps(self.gate.record("next"))
        original = dict(allow_power=False, node="next", members={"old": 11})
        broker = Broker(self.gate, "next", ControlPlane("/unused"), None, 100, 101, ["next"],
                        local_config=original)
        arm = dict(self.request, operation="arm")
        with patch("broker.policy", return_value=original) as current:
            with self.assertRaises(PermissionError):
                broker.permit(0, arm)
            self.assertFalse(broker.armed)
            current.return_value = dict(original, allow_power=True, members={"old": 12})
            with self.assertRaises(PermissionError):
                broker.permit(0, arm)
            current.return_value = dict(original, allow_power=True)
            self.assertFalse(broker.permit(100, arm))
            self.assertTrue(broker.permit(0, arm))
            self.assertIsInstance(broker.plane, PowerPlane)
            current.return_value = original
            with self.assertRaises(PermissionError):
                broker.permit(100, self.request)

    def test_authorization_lost_after_restart_and_failed_boot(self):
        self.records["last-writer"] = json.dumps(self.gate.record("next"))
        broker = Broker(self.gate, "next", None, None, 100, 101, ["next"])
        arm = dict(self.request, operation="arm")
        worker = dict(self.request, operation="worker")
        self.assertFalse(broker.permit(101, arm))
        self.assertFalse(broker.permit(101, worker))
        self.assertTrue(broker.permit(0, arm))
        self.assertFalse(broker.permit(100, worker))
        self.assertTrue(broker.permit(101, worker))
        self.assertFalse(broker.permit(101, self.request))
        restarted = Broker(self.gate, "next", None, None, 100, 101, ["next"])
        self.assertFalse(restarted.permit(101, worker))
        self.assertFalse(broker.permit(100, dict(self.request, operation="boot", system="wrong")))
        self.assertFalse(broker.permit(101, worker))

    def test_local_primary_uses_the_hba_loopback_rule_only_on_its_owner(self):
        mesh = {"vps": "10.79.44.1:15432", "vps-contabo": "10.79.44.2:15432"}
        self.assertEqual(production_backends("vps-1", mesh), mesh)
        for local, peer in [("vps", "vps-contabo"), ("vps-contabo", "vps")]:
            result = production_backends(local, mesh)
            self.assertEqual(result[local], "127.0.0.1:15432")
            self.assertEqual(result[peer], mesh[peer])
            with self.assertRaises(ValueError):
                production_backends(peer, result)

    def test_legacy_start_or_fixed_route_denies_enrollment(self):
        paths = dict.fromkeys(LEGACY_UNITS, "/dev/null")
        proxy = "127.0.0.1:25435"
        self.assertFalse(list(legacy_blockers(paths, proxy, [(False, "no")])))
        for files, target, workers in (
            ({}, proxy, []), (dict(paths, restart_grant=True), proxy, []),
            (paths, "127.0.0.1:5432", []), (paths, "10.79.44.1:15432", []), (paths, "127.0.0.1:15432", []),
            (paths, proxy, [(False, "unless-stopped")]), (paths, proxy, [(True, "no")]),
        ):
            reasons = list(legacy_blockers(files, target, workers))
            self.assertTrue(reasons)
            broker = Broker(self.gate, "next", None, None, 100, 101, ["next"], Mock(return_value=reasons))
            self.assertFalse(broker.permit(0, dict(self.request, operation="arm")))
            broker.armed = True
            with patch("broker.consume", return_value=True) as consume:
                self.assertFalse(broker.permit(100, dict(self.request, operation="adopt")))
                consume.assert_not_called()
            self.assertFalse(broker.armed)
            broker.armed = True
            self.assertFalse(broker.permit(100, self.request))
        self.txn.assert_not_called()

    def test_no_cached_promotion_path_on_cold_boot(self):
        cfg = replica_config({"tags": {"failover_priority": 100}, "bootstrap": {"initdb": []},
                              "postgresql": {"pre_promote": "/bin/true",
                                             "remove_data_directory_on_rewind_failure": True}})
        self.assertNotIn("bootstrap", cfg)
        self.assertTrue(cfg["tags"]["nofailover"])
        self.assertNotIn("failover_priority", cfg["tags"])
        self.assertEqual(cfg["postgresql"]["pre_promote"], "/bin/false")
        self.assertFalse(cfg["postgresql"]["remove_data_directory_on_rewind_failure"])

    def test_maintenance_or_returned_member_prevents_promotion_even_when_stopped(self):
        for name in ("maintenance", "failover", "members/old"):
            with patch.dict(self.rev, {encode(self.gate.prefix + name): "99"}):
                self.assertFalse(self.allow())
        self.assertTrue(self.allow())

    def test_nonce_not_reusable_even_after_same_writer_returns(self):
        self.assertTrue(self.allow())
        self.assertFalse(self.allow())

    def test_changed_election_or_writer_between_observations(self):
        for key in self.records:
            with self.subTest(key=key):
                def change(_):
                    self.rev[encode(self.gate.prefix + key)] += "1"
                    return True
                self.assertFalse(self.allow(change))

    def test_mismatched_system_scope_or_candidate(self):
        for field in ("scope", "candidate", "nonce"):
            with patch.dict(self.request, {field: "other"}):
                self.assertFalse(self.allow())
        self.records["initialize"] = "123"
        with self.assertRaises(ValueError):
            self.allow()
        self.read.assert_not_called()

    def test_no_restart_barrier_or_late_confirmation(self):
        self.assertFalse(self.allow(lambda _: False))
        with patch("fencing.time.monotonic", side_effect=[1, 5]):
            self.assertFalse(self.allow())
        self.assertTrue(all("compare" not in call.args[0] for call in self.txn.call_args_list))

    def test_ambiguous_power_and_permission(self):
        for override in ({"real_status": "started"}, {"is_processing": True},
                         {"real_status": "unknown", "status": "unknown"}):
            self.read.side_effect = [(self.stopped, True), (dict(self.stopped, **override), True)]
            self.assertFalse(self.allow())
        self.read.side_effect = [(self.stopped, False)]
        self.assertFalse(self.allow())
        self.read.side_effect = TimeoutError()
        with self.assertRaises(TimeoutError):
            self.allow()
        self.assertTrue(all("compare" not in call.args[0] for call in self.txn.call_args_list))

    def test_wrong_resource_and_pending_contabo(self):
        for change in ({"name": "other"}, {"id": 5}, {"ips": []}):
            with self.assertRaises(ValueError):
                self.src.state(dict(self.stopped, **change))
        obj = dict(name="next", instanceId=2, ipConfig={"v4": {"ip": self.dst.ip}})
        for state in ("running", "unknown", "stopping", "error", "rescue", "stopped"):
            obj["status"] = state
            self.assertEqual(confirmed(self.dst, lambda _: (obj, True), lambda _: True), state == "stopped")


class ProductionProfileTest(unittest.TestCase):
    def test_transient_or_persistent_boot_route_collision(self):
        from boot_guard import wait_mesh

        busy = b'[{"priority":10444}]'
        with patch("boot_guard.time.sleep"), patch("boot_guard.subprocess.check_output") as rules:
            rules.side_effect = [busy, busy, b'[{"priority":10445}]']
            wait_mesh()
            self.assertEqual(rules.call_count, 3)
            rules.side_effect = None
            rules.return_value = busy
            with self.assertRaises(RuntimeError):
                wait_mesh()


    def test_only_eligible_nodes_have_a_fenced_promotion_path(self):
        from unit_profiles import database, NODES, render
        for name in NODES:
            cfg = database(name)
            self.assertNotIn("bootstrap", cfg)
            self.assertNotIn(name, cfg["rejoin"]["peers"])
            self.assertNotIn("vps-1", cfg["rejoin"]["peers"])
            self.assertIn("PGPASSFILE=" + cfg["rejoin"]["passfile"], render(name)["xz-patroni.service"])
            self.assertEqual(cfg["postgresql"]["authentication"]["replication"]["sslmode"], "verify-full")
            if name == "vps-1":
                self.assertEqual(cfg["tags"], {"nofailover": True})
                self.assertEqual(cfg["postgresql"]["pre_promote"], "/bin/false")
            else:
                unit = render(name)["xz-worker.service"].splitlines()
                self.assertIn("KillMode=mixed", unit)
                self.assertIn("TimeoutStopSec=infinity", unit)
                self.assertEqual(cfg["watchdog"]["mode"], "required")
                self.assertTrue(cfg["postgresql"]["pre_promote"].endswith("pre_promote.py xz " + name))
            cold = replica_config(cfg)
            self.assertEqual(cold["tags"], {"nofailover": True})
            self.assertEqual(cold["postgresql"]["pre_promote"], "/bin/false")

    def test_handoff_must_observe_the_same_cluster_and_single_original_writer(self):
        from cutover import validate, OLD, SG, AUX
        from traffic import Unsafe

        nodes = {name: dict(node=name, version="live", database=dict(
            system="321", timeline="2", standby=name != OLD)) for name in (OLD, SG, AUX)}
        validate(nodes)
        with self.assertRaises(Unsafe):
            validate({OLD: nodes[OLD], SG: nodes[SG]})
        for host, change in ((OLD, dict(standby=True)), (SG, dict(standby=False)),
                             (AUX, dict(system="654")), (SG, dict(timeline="3"))):
            with self.subTest(host=host, change=change), self.assertRaises(Unsafe):
                validate(dict(nodes, **{host: dict(nodes[host], database=dict(nodes[host]["database"], **change))}))
        with self.assertRaises(Unsafe):
            validate(dict(nodes, **{AUX: dict(nodes[AUX], version="stale")}))

    def test_maintenance_aborts_before_any_job_stop(self):
        import cutover as c
        from traffic import Unsafe

        events = []
        class Peer:
            def __init__(self, name):
                self.name = name
                self.ready = dict(node=name, version="approved", port=23456,
                                  pair="a" * 64 if name != c.AUX else None,
                                  database=dict(system="321", timeline="2", standby=name != c.OLD))

            def call(self, op):
                events.append((self.name, op))
                return self.name != c.SG or op != failure

        nodes = {n: Peer(n) for n in (c.OLD, c.SG, c.AUX)}
        with patch.object(c, "Traffic") as traffic, patch.object(c, "maintenance_isolated", return_value=True):
            failure = ""
            nodes[c.SG].ready["pair"] = "b" * 64
            with self.assertRaises(Unsafe):
                c.withdraw(nodes)
            self.assertFalse(events)
            nodes[c.SG].ready["pair"] = "a" * 64
            for failure in ("pin", "withdraw", "pause", "drained", "unchanged"):
                with self.subTest(failure=failure):
                    events.clear()
                    with self.assertRaises(Unsafe):
                        c.withdraw(nodes, timeout=0 if failure == "drained" else 10)
                    self.assertNotIn("stop_jobs", [op for _, op in events])
                    resumed = [name for name, op in events if op == "resume"]
                    restored = [name for name, op in events if op == "restore"]
                    self.assertEqual(resumed, [] if failure == "unchanged" else
                                     [c.OLD] if failure == "pin" else list(nodes))
                    self.assertEqual(restored, resumed)
                    if restored:
                        self.assertLess(max(i for i, (_, op) in enumerate(events) if op == "resume"),
                                        min(i for i, (_, op) in enumerate(events) if op == "restore"))
            failure = ""
            events.clear()
            c.withdraw(nodes)
            self.assertEqual([op for _, op in events][-3:], ["drained"] * 3)
            self.assertNotIn("resume", [op for _, op in events])
            self.assertTrue(traffic.return_value.wait.called)

    def test_operations_checkpoint_rejects_application_change_and_stale_tip(self):
        import cutover
        from cutover_checkpoint import operations
        from traffic import Unsafe

        fleet = Mock()
        tip = "a" * 40
        for observed, changed in (("b" * 40, ""), (tip, "ops/ha/x.py\nworker.go"),
                                  (tip, "ops/rollout/trio_release.py")):
            fleet.git.side_effect = [observed, changed]
            with self.assertRaises(Unsafe):
                operations(fleet, {"sha": "c" * 40}, tip)

    def test_reverse_wal_failure_reseals_before_reauthorization(self):
        import cutover as c
        from traffic import Unsafe

        events = []
        class Peer:
            ready = dict(version="live")

            def __init__(self, host):
                self.host = host

            def call(self, op, **params):
                events.append((self.host, op))
                if op == "watermark":
                    return "1/A123000"
                return (self.host, op) != fail

        nodes = {n: Peer(n) for n in (c.OLD, c.SG, c.AUX)}
        with patch.object(c, "Traffic"):
            for fail in ((c.OLD, "prove"), (c.AUX, "prove"), (c.SG, "open"), (c.SG, "seal")):
                events.clear()
                with self.subTest(fail=fail), self.assertRaises(Unsafe):
                    c.reverse_test(nodes)
                self.assertIn((c.SG, "seal"), events)
                restored = [name for name, action in events if action == "restore_grant"]
                if fail[1] == "seal":
                    self.assertEqual(restored, [])
                    self.assertNotIn((c.OLD, "restart_jobs"), events)
                    continue
                self.assertEqual(restored, [c.SG, c.OLD])
                self.assertLess(events.index((c.SG, "seal")), events.index((c.SG, "restore_grant")))
                self.assertLess(events.index((c.OLD, "restore_grant")), events.index((c.OLD, "restart_jobs")))
                self.assertLess(events.index((c.SG, "restart_jobs")), events.index((c.OLD, "resume")))
            events.clear()
            fail = None
            self.assertEqual(c.reverse_test(nodes), "1/A123000")
            self.assertEqual([n for n, op in events if op == "prove"], [c.OLD, c.AUX])
            self.assertNotIn((c.OLD, "restore_grant"), events)

    def test_base_preserves_tuning_without_inheriting_roles(self):
        from unit_profiles import base_config
        settings = dict(unix_socket_permissions="0770", shared_buffers="128MB", restart_after_crash="off",
                        default_transaction_read_only="on", primary_conninfo="obsolete", synchronous_standby_names="old")
        result = base_config(settings, False)
        self.assertNotIn("obsolete", result)
        self.assertNotIn("old", result)
        self.assertIn("128MB", result)
        with self.assertRaises(ValueError):
            base_config(settings, True)
        with self.assertRaises(ValueError):
            base_config(dict(settings, shared_buffers="128MB\ninclude='unsafe'"), False)


if __name__ == "__main__":
    unittest.main()
