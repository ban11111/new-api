"""Real ingress evidence must survive mixed versions, outages and interrupted switches."""

import unittest
from unittest.mock import Mock, patch

from traffic import Throttled, Unsafe
import trio_traffic as traffic
from trio_traffic import AUX, EDGES, OLD, SG, WEIGHTS, Traffic


class Router:
    def __init__(self, name, peers, versions):
        self.name = name
        self.peers = peers
        self.versions = versions
        self.port = {SG: 22494, OLD: 22294, AUX: 22594}[name]
        self.withdrawn = False
        self.requests = {}
        self.tag = ""
        self.hits = 0
        self.actions = []
        self.idle = Mock(return_value=True)
        self.blocked = Mock(return_value=True)
        self.distributions = []
        self.corrupt = None
        self.check = Mock()
        self.lose_ack = False

    def control(self, action="status", **params):
        if action == "probe":
            self.tag, self.hits = params["tag"], 0
        elif action != "status":
            if params["from"] != self.port:
                raise Unsafe("stale generation")
            self.actions.append(action)
            if action == "withdraw":
                self.withdrawn = True
            elif action == "restore":
                self.withdrawn = False
            elif action == "switch":
                if not self.withdrawn:
                    raise Unsafe("switch before withdrawal")
                self.port = params["to"]
                if self.lose_ack:
                    raise ConnectionError("lost acknowledgement")
            else:
                raise AssertionError(action)
        return {"active": self.port, "withdrawn": self.withdrawn,
                "probe": [self.tag, self.hits], "requests": dict(self.requests)}

    def probe(self, tag, count):
        if self.name not in EDGES:
            raise AssertionError("auxiliary is not an ingress")
        if self.distributions:
            admissions = self.distributions.pop(0)
        else:
            enabled = [name for name, peer in self.peers.items() if not peer.withdrawn]
            if len(enabled) == len(self.peers):
                admissions = [name for name in enabled for _ in range(WEIGHTS[name])]
            else:
                # Deliberately not proportional during a withdrawal.
                admissions = (enabled * count)[:count]
        results = []
        for name in admissions:
            router = self.peers[name]
            if router.tag != tag:
                raise AssertionError("router was not armed")
            router.hits += 1
            results.append(self.versions[name])
        if self.corrupt:
            self.corrupt(results)
        return results


class TrafficTests(unittest.TestCase):
    def setUp(self):
        self.versions = {SG: "new", OLD: "old", AUX: "old"}
        self.nodes = {}
        for name in WEIGHTS:
            self.nodes[name] = Router(name, self.nodes, self.versions)
        self.flow = Traffic(self.nodes, timeout=0)
        sleep = patch.object(traffic.time, "sleep")
        sleep.start()
        self.addCleanup(sleep.stop)

    def switch(self):
        self.flow.timeout = 5
        return self.flow.switch(OLD, 22294, {"port": 22994, "version": "new"},
                                self.versions, lambda: None)

    def test_maintenance_requires_two_independent_non_application_responses(self):
        ports = {name: n.port for name, n in self.nodes.items()}
        for node in self.nodes.values():
            node.withdrawn = True
            node.call = Mock(return_value=503)
        self.assertTrue(traffic.maintenance_isolated(self.nodes, ports))
        self.nodes[OLD].call.return_value = 429
        with self.assertRaises(Unsafe):
            traffic.maintenance_isolated(self.nodes, ports)
        def hit(*args, **kwargs):
            self.nodes[AUX].hits += 1
            return 503
        self.nodes[OLD].call.side_effect = hit
        with self.assertRaisesRegex(Unsafe, "application"):
            traffic.maintenance_isolated(self.nodes, ports)

    def test_real_weights_by_tag_and_mixed_version_counts(self):
        self.assertEqual(self.flow.wait(self.versions), {SG: WEIGHTS, OLD: WEIGHTS})
        self.nodes[OLD].corrupt = lambda hits: hits.__setitem__(0, "old")
        with self.assertRaisesRegex(Unsafe, "versions"):
            self.flow.wait(self.versions)

    def test_only_repeat_fresh_probes_on_inexact_round_robin(self):
        self.flow.timeout = 5
        self.nodes[OLD].distributions = [[SG] * 5 + [OLD] * 4 + [AUX] * 2]
        self.assertEqual(self.flow.wait(self.versions), {SG: WEIGHTS, OLD: WEIGHTS})
        self.nodes[SG].distributions = [[SG] * 11] * 3
        with self.assertRaisesRegex(Unsafe, "converge"):
            self.flow.wait(self.versions)

    def test_missing_duplicate_and_overwritten_tag_are_unsafe(self):
        for key, value in (("hits", 2), ("hits", 0), ("tag", "other"), ("port", 22999)):
            with self.subTest(key=key, value=value):
                original = getattr(self.nodes[AUX], key)
                self.nodes[OLD].corrupt = lambda _: setattr(self.nodes[AUX], key, value)
                with self.assertRaises(Unsafe):
                    self.flow.wait(self.versions)
                setattr(self.nodes[AUX], key, original)

    def test_withdrawal_must_be_complete_on_both_ingresses(self):
        self.nodes[OLD].withdrawn = True
        self.nodes[OLD].distributions = [[SG] * 11]
        with self.assertRaisesRegex(Unsafe, "converge"):
            self.flow.wait(self.versions, OLD)
        self.nodes[OLD].distributions = [[SG] * 9 + [OLD, AUX]]
        with self.assertRaisesRegex(Unsafe, "converge"):
            self.flow.wait(self.versions, OLD)

    def test_long_sessions_on_other_nodes_and_old_ports_never_block_current_switch(self):
        self.nodes[SG].requests["22494"] = 2
        self.nodes[OLD].requests["22293"] = 1
        self.assertEqual(self.switch(), {SG: WEIGHTS, OLD: WEIGHTS})
        self.nodes[SG].idle.assert_not_called()
        self.nodes[AUX].idle.assert_not_called()
        self.assertEqual(self.versions[OLD], "new")
        self.assertEqual(self.nodes[OLD].actions, ["withdraw", "switch", "restore"])
        for edge in EDGES:
            hits = self.flow.withdrawal[edge]
            self.assertEqual(hits[OLD], 0)
            self.assertGreater(min(hits[SG], hits[AUX]), 0)
        self.nodes[OLD].withdrawn = True
        self.assertEqual(self.switch(), {SG: WEIGHTS, OLD: WEIGHTS})
        self.assertIsNone(self.flow.withdrawal)

    def test_busy_generation_restores_without_switch_or_force(self):
        self.nodes[OLD].requests["22294"] = 1
        with self.assertRaisesRegex(Unsafe, "draining"):
            self.flow.switch(OLD, 22294, {"port": 22994, "version": "new"},
                             self.versions, self.fail)
        self.assertEqual(self.nodes[OLD].actions, ["withdraw", "restore"])
        self.assertEqual(self.nodes[OLD].port, 22294)

    def test_late_admission_between_confirmation_and_switch_is_not_cut(self):
        self.flow.timeout = 5
        def confirm():
            self.nodes[OLD].requests["22294"] = 1

        with self.assertRaisesRegex(Unsafe, "late admission"):
            self.flow.switch(OLD, 22294, {"port": 22994, "version": "new"},
                             self.versions, confirm)
        self.assertEqual(self.nodes[OLD].actions, ["withdraw", "restore"])

    def test_lost_switch_reply_does_not_blindly_restore_or_retry(self):
        self.nodes[OLD].lose_ack = True
        with self.assertRaises(ConnectionError):
            self.switch()
        self.assertTrue(self.nodes[OLD].withdrawn)
        self.assertEqual(self.nodes[OLD].actions, ["withdraw", "switch"])
        self.assertEqual(self.switch(), {SG: WEIGHTS, OLD: WEIGHTS})
        self.assertEqual(self.nodes[OLD].actions, ["withdraw", "switch", "restore"])

    def test_429_is_never_an_application_failure(self):
        self.nodes[SG].probe = Mock(side_effect=Throttled("429"))
        with self.assertRaisesRegex(Throttled, "budget"):
            self.switch()
        self.assertEqual(self.nodes[SG].probe.call_count, 1)
        self.assertEqual(self.nodes[OLD].actions, ["withdraw", "restore"])

    def test_auxiliary_offline_requires_persistent_fences_and_exact_7_3(self):
        del self.nodes[AUX], self.versions[AUX]
        self.flow = Traffic(self.nodes, timeout=0)
        self.nodes[OLD].blocked.return_value = False
        with self.assertRaisesRegex(Unsafe, "isolated"):
            self.flow.wait(self.versions)
        self.nodes[OLD].blocked.return_value = True
        expected = {edge: {SG: 7, OLD: 3} for edge in EDGES}
        self.assertEqual(self.switch(), expected)
        self.nodes[OLD].blocked.side_effect = [True, False]
        with self.assertRaisesRegex(Unsafe, "isolated"):
            self.flow.wait(self.versions)
        for edge in EDGES:
            self.assertEqual(self.flow.withdrawal[edge], {SG: 10, OLD: 0})

    def test_idle_checks_active_production_port_before_and_after_tcp_evidence(self):
        first = {"active": 22494, "withdrawn": True, "requests": {"22394": 1}}
        after = dict(first, requests={"22494": 1})
        with patch.object(traffic, "service_pid", return_value=52), \
             patch.object(traffic, "control", side_effect=[first, after]) as control, \
             patch.object(traffic, "run", side_effect=[
                 "LISTEN 0 4096 127.0.0.1:19433 0.0.0.0:* users:((router,pid=52,fd=1))", ""
             ]):
            self.assertFalse(traffic.idle(SG))
            self.assertEqual(control.call_args.args, ("/var/lib/xingzhi-rapid-router/control.sock",))

    def test_aux_fence_is_syn_only_and_private_per_ingress(self):
        for name, dst in ((SG, "10.79.45.3/32"), (OLD, "10.79.43.1/32")):
            rule, unit = traffic.fence_spec(name)
            self.assertEqual(rule[rule.index("-d") + 1], dst)
            self.assertEqual(rule[rule.index("--dport") + 1], "14334")
            self.assertEqual(rule[rule.index("--ctstate") + 1], "NEW")
            self.assertIn("--syn", rule)
            self.assertIn(b"-I OUTPUT 1", unit)
            self.assertIn(b"-D OUTPUT", unit)
            self.assertNotIn(b"restart", unit)
        with self.assertRaises(Unsafe):
            traffic.fence_spec(AUX)


if __name__ == "__main__":
    unittest.main()
