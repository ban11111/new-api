"""No network or production credentials. Exercise the HTTP boundary with synthetic data."""

import contextlib
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch

import trio_alert as alert


NOW = 1_800_000_000
NORMAL = (True, "inactive", "success", 0)
LIVE = {"sha": "a" * 40, "version": "v1.0.0-20261226-aaaaaaaa"}
GROUP, THREAD = -10001, 33


def state():
    return dict(schema=3, live=LIVE.copy(), running=None, frozen=False,
                pending=None, previous=None, behind=None, trial=None,
                history=[], events=[[NOW - 600, "operator resumed empty queue"]],
                retired=[], drained={})


class Alerts(unittest.TestCase):
    def setUp(self):
        self.files = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.notice = self.files / "notice.json"
        self.watch = self.files / "watch.json"
        self.doc = state()
        self.write("journal", self.doc)
        self.heartbeat(NOW - 1)
        # The legacy recipient differs from the trusted system topic.
        self.write("telegram", ["12345:" + "Z" * 24, -222])
        self.write("telegram.topic", dict(chat_id=GROUP, message_thread_id=THREAD))
        self.enterContext(patch.dict(os.environ, CREDENTIALS_DIRECTORY=str(self.files),
                                     STATE_DIRECTORY=str(self.files)))
        self.systemd = self.enterContext(patch.object(alert, "observation", return_value=NORMAL))
        self.https = self.enterContext(patch.object(alert.http.client, "HTTPSConnection"))
        self.udp = self.enterContext(patch.object(alert.socket, "socket")).return_value.__enter__.return_value
        self.conn = self.https.return_value
        self.reply = {"message_id": 7, "chat": {"id": GROUP}, "message_thread_id": THREAD}
        self.conn.getresponse.return_value = self.response(self.reply)

    def response(self, data, status=200):
        body = data if status != 200 else {"ok": True, "result": data}
        return Mock(status=status, read=Mock(return_value=json.dumps(body).encode()))

    def write(self, name, data):
        (self.files / name).write_text(json.dumps(data))

    def heartbeat(self, at, sha=LIVE["sha"]):
        (self.files / "last-ok").write_text(f"{at} {sha}\n")

    def check(self, now=NOW):
        self.write("journal", self.doc)
        alert.check(self.files, self.notice, now)

    def incidents(self, runtime=NORMAL, last=NOW - 60):
        return alert.evaluate(self.doc, f"{last} {LIVE['sha']}", runtime, NOW)[1]

    def forms(self):
        return [json.loads(c.args[2]) for c in self.conn.request.call_args_list]

    def packet(self, at, proof=None, version=LIVE["version"]):
        return alert.heartbeat(self.doc, version, {}, at if proof is None else proof, at)

    def test_network_warning_uses_fixed_peer_labels_and_recovers(self):
        rows = {h: dict(host=h, at=NOW, recent={}) for h in alert.HOSTS}
        self.write("network", rows.pop("vps"))
        rows["vps-contabo"]["recent"] = {"vps-1/mesh": NOW, "secret": NOW}
        self.write("peers", rows)
        self.check()
        self.assertIn("WireGuard", self.forms()[0]["text"])
        self.assertNotIn("secret", self.forms()[0]["text"])
        self.check()
        self.assertEqual(len(self.forms()), 1)
        self.heartbeat(NOW + 189)
        self.write("network", dict(host="vps", at=NOW + 189, recent={}))
        self.check(NOW + 190)
        self.assertEqual(len(self.forms()), 1)
        rows["vps-contabo"].update(at=NOW + 191, recent={})
        self.write("peers", rows)
        self.check(NOW + 191)
        self.assertIn("网络采样恢复正常", self.forms()[-1]["text"])

    def test_frozen_pair_recovers_only_the_reporting_primary(self):
        self.doc.update(frozen=True, behind=LIVE)
        self.write("network", dict(host="vps", at=NOW, recent={}))
        self.write("peers", {})
        self.check()
        self.assertIn("vps-contabo 网络采样已中断", self.forms()[-1]["text"])
        self.write("peers", {"vps-contabo": dict(host="vps-contabo", at=NOW + 10, recent={})})
        self.check(NOW + 10)
        text = self.forms()[-1]["text"]
        self.assertIn("vps-contabo 网络采样恢复正常", text)
        self.assertNotIn("发布巡检已恢复", text)
        self.assertEqual(set(json.loads(self.notice.read_text())["sent"]), {"aux", "frozen"})

    def test_read_only_probe_never_sends_a_message_and_hides_identifiers(self):
        bot = {"id": 91, "is_bot": True, "username": "private_test_bot"}
        chat = {"id": GROUP, "type": "supergroup", "is_forum": True,
                "permissions": {"can_send_messages": True}}
        member = {"status": "member", "user": bot}
        self.conn.getresponse.side_effect = [self.response(v) for v in (bot, chat, member)]
        with contextlib.redirect_stdout(io.StringIO()) as output:
            alert.main(["--probe"])
        self.assertEqual(output.getvalue().strip(), "Bot group permission confirmed")
        self.assertEqual([c.args[1].rsplit("/", 1)[1] for c in self.conn.request.call_args_list],
                         ["getMe", "getChat", "getChatMember"])
        self.assertEqual(self.forms(), [{}, {"chat_id": GROUP}, {"chat_id": GROUP, "user_id": 91}])
        self.assertFalse(self.notice.exists())

    def test_probe_rejects_banned_or_muted_bot_and_wrong_forum(self):
        bot = {"id": 91, "is_bot": True}
        for group, forum, role, can, user in (
            (GROUP, True, "kicked", True, 91),
            (GROUP, True, "member", False, 91),
            (GROUP, True, "administrator", True, 92),
            (GROUP - 1, True, "member", True, 91),
            (GROUP, False, "creator", True, 91),
        ):
            chat = {"id": group, "type": "supergroup", "is_forum": forum,
                    "permissions": {"can_send_messages": can}}
            member = {"status": role, "user": dict(bot, id=user)}
            self.conn.getresponse.side_effect = [self.response(v) for v in (bot, chat, member)]
            with self.subTest(role=role, group=group, user=user), self.assertRaises(ValueError):
                alert.probe(self.files)
        self.assertTrue(all("text" not in f for f in self.forms()))

    def test_explicit_test_is_one_receipted_delivery_to_the_topic_only(self):
        with contextlib.redirect_stdout(io.StringIO()):
            alert.main(["--test"])
        self.assertEqual(self.forms(), [dict(chat_id=GROUP, message_thread_id=THREAD, text=alert.TEST)])
        self.assertEqual(self.forms()[0]["text"].splitlines()[0], "星织发布告警演练")
        self.https.assert_called_once_with("api.telegram.org", timeout=10)
        self.assertFalse(self.notice.exists())
        self.systemd.assert_not_called()

    def test_no_legacy_recipient_fallback_or_false_ack(self):
        for bad in [dict(self.reply, chat={"id": -222}), dict(self.reply, message_thread_id=1),
                    dict(self.reply, message_id=0), dict(self.reply, message_id=True)]:
            self.conn.getresponse.return_value = self.response(bad)
            with self.assertRaises(alert.DeliveryError):
                alert.notify(self.files, alert.TEST)
        self.https.reset_mock()
        (self.files / "telegram.topic").unlink()
        with self.assertRaises(alert.DeliveryError):
            alert.notify(self.files, alert.TEST)
        self.write("telegram.topic", dict(chat_id=GROUP, message_thread_id=False))
        with self.assertRaises(alert.DeliveryError):
            alert.notify(self.files, alert.TEST)
        self.https.assert_not_called()

    def test_check_is_offline_and_never_opens_bot_files(self):
        for f in ("telegram", "telegram.topic"):
            (self.files / f).unlink()
        with patch.object(alert.time, "time", return_value=NOW), contextlib.redirect_stdout(io.StringIO()) as output:
            alert.main(["--check"])
        self.assertEqual(output.getvalue().strip(), "incidents none")
        self.https.assert_not_called()
        self.assertFalse(self.notice.exists())

    def test_locks_are_not_network_outage_claims_and_first_contention_is_silent(self):
        for codes, category in ((alert.LOCKS, "lock"), (alert.BUSY, "busy")):
            for code, host in codes.items():
                msg = self.incidents((True, "failed", "exit-code", code))[category]
                self.assertIn(host, msg)
                self.assertNotIn("断网", msg)
        self.assertEqual(self.incidents((True, "failed", "exit-code", 50)), {})
        self.assertIn("throttle", self.incidents((True, "failed", "exit-code", 43)))
        self.assertIn("stale", self.incidents(last=NOW - 361))
        self.assertIn("timer", self.incidents((False, *NORMAL[1:])))
        self.assertIn("failed", self.incidents((True, "failed", "signal", 9)))

    def test_rollback_and_migration_failure_survive_follow_up_events(self):
        self.doc.update(frozen=True)
        self.doc["events"] += [[NOW - 10, "mandatory snapshot failed " + "b" * 40],
                               [NOW - 8, "frozen Unsafe"]]
        self.assertEqual(set(self.incidents()), {"snapshot", "frozen"})
        self.doc["events"] += [[NOW - 6, "mandatory snapshot verified " + "b" * 40],
                               [NOW - 3, "rollback complete " + "a" * 64],
                               [NOW - 1, "drained vps " + "c" * 64]]
        self.doc["history"] = [{"mode": "rollback", "source": "c" * 64}]
        self.assertIn("回滚", self.incidents()["frozen"])
        self.doc["rehearsal"] = {"candidate": "c" * 64}
        self.assertNotIn("回滚", self.incidents()["frozen"])
        self.doc["running"] = {"mode": "forward"}
        self.assertIn("interrupted", self.incidents())

    def test_frozen_manual_snapshot_requires_failure_and_matching_success_then_new_tick(self):
        sha = "b" * 40
        self.doc["frozen"] = True
        self.doc["events"].append([NOW - 1, "mandatory snapshot intent " + sha])
        self.assertEqual(set(self.incidents()), {"frozen"})
        self.doc["events"].append([NOW, "mandatory snapshot failed " + sha])
        self.check()
        self.assertIn("快照", self.forms()[0]["text"])
        self.doc["frozen"] = False
        self.doc["events"] += [[NOW + 1, "mandatory snapshot intent " + sha],
                               [NOW + 2, "mandatory snapshot verified " + "c" * 40],
                               [NOW + 3, "forward complete " + alert.digest(LIVE)]]
        self.heartbeat(NOW + 4)
        self.check(NOW + 5)
        self.assertEqual(len(self.forms()), 1)
        self.doc["events"].append([NOW + 6, "mandatory snapshot verified " + sha])
        self.check(NOW + 7)
        self.assertEqual(len(self.forms()), 1)
        self.heartbeat(NOW + 8)
        self.check(NOW + 9)
        self.assertEqual(len(self.forms()), 2)
        self.assertIn("已恢复", self.forms()[1]["text"])
        self.assertEqual(alert.read_json(self.notice)["sent"], {})

    def test_missing_failure_history_cannot_prove_snapshot_recovery(self):
        sha = "b" * 40
        self.doc["events"].append([NOW, "mandatory snapshot failed " + sha])
        self.check()
        self.doc["events"] = [[NOW - 1, "mandatory snapshot verified " + sha]]
        self.heartbeat(NOW + 1)
        self.check(NOW + 2)
        self.assertEqual(len(self.forms()), 1)
        self.assertIn("snapshot", alert.read_json(self.notice)["sent"])

    def test_system_bus_failure_is_reported_without_diagnostics(self):
        self.systemd.side_effect = PermissionError("sensitive system bus diagnostics")
        self.check()
        self.assertIn("无法核实", self.forms()[0]["text"])
        self.assertNotIn("sensitive", str(self.forms()) + self.notice.read_text())

    def test_capacity_details_deduplicate_drift_and_expire_with_event(self):
        self.doc.update(pending=LIVE)
        self.doc["events"].append([NOW, "waiting for capacity"])
        cpu = dict(host="vps", resource="cpu_milli", actual=-20, minimum=1000)
        pool = dict(host="cluster", resource="sql", actual=95, maximum=94,
                    nodes=dict(zip(alert.HOSTS, (31, 32, 18))), offline_aux=True, reserve=14)
        self.doc["capacity_history"] = [dict(event=1, sha=LIVE["sha"], shortages=[cpu, pool])]
        self.check()
        text = self.forms()[0]["text"]
        self.assertIn("vps CPU 余量 -20 毫核，最低 1000 毫核", text)
        self.assertIn("集群 PostgreSQL 预计连接数 95，上限 94", text)
        self.assertIn("vps-1 离线预留 18、公共预留 14", text)
        cpu["actual"] = 700
        self.check(NOW + 30)
        self.assertEqual(len(self.forms()), 1)
        cpu.update(host="vps-contabo", minimum=2000)
        self.check(NOW + 60)
        self.assertIn("vps-contabo CPU 余量 700 毫核，最低 2000 毫核", self.forms()[1]["text"])
        self.doc["previous"] = LIVE
        self.doc["events"].append([NOW, "waiting for rollback capacity"])
        self.assertNotIn("CPU", self.incidents()["standby"])
        self.doc["capacity_history"][0]["event"] = 2
        self.assertIn("CPU", self.incidents()["standby"])

    def test_capacity_pending_and_partial_auxiliary_isolation_are_distinct(self):
        self.doc.update(pending=LIVE, behind=LIVE)
        self.doc["events"] += [[NOW - 2, "isolating auxiliary"], [NOW, "waiting for capacity"]]
        self.assertEqual(set(self.incidents()), {"capacity", "aux"})
        self.assertIn("尚未确认", self.incidents()["aux"])
        self.doc["events"].append([NOW, "both ingresses exclude auxiliary"])
        self.assertIn("已隔离", self.incidents()["aux"])
        self.doc["previous"] = LIVE
        self.doc["events"].append([NOW, "waiting for rollback capacity"])
        self.assertIn("standby", self.incidents())

    def test_recovery_requires_later_heartbeat_success_matching_release_and_no_transition(self):
        self.doc["frozen"] = True
        self.check()
        self.check(NOW + 50)
        self.assertEqual(len(self.forms()), 1)
        self.doc["frozen"] = False
        self.check(NOW + 55)
        self.heartbeat(NOW + 57, "b" * 40)
        self.check(NOW + 60)
        self.heartbeat(NOW + 62)
        self.systemd.return_value = (True, "activating", "success", 0)
        self.check(NOW + 63)
        self.systemd.return_value = NORMAL
        self.doc["running"] = {"mode": "rollback"}
        self.check(NOW + 64)
        self.assertEqual(len(self.forms()), 1)
        self.doc["running"] = None
        self.check(NOW + 65)
        self.check(NOW + 70)
        self.assertEqual(len(self.forms()), 2)
        self.assertIn("已恢复", self.forms()[-1]["text"])

    def test_drain_needs_three_node_receipts_before_recovery(self):
        previous = dict(sha="b" * 40, version="v1.0.0-20261225-bbbbbbbb")
        old, live = alert.digest(previous), alert.digest(LIVE)
        self.doc["retired"] = [previous]
        self.doc["history"] = [dict(mode="forward", source=old, dest=live)]
        self.doc["drained"] = {old: ["vps", "vps-contabo"]}
        self.doc["events"] = [[NOW - 1900, "forward complete " + live]]
        self.check()
        self.assertIn("vps-1", self.forms()[0]["text"])
        self.doc["retired"] = []
        self.heartbeat(NOW + 1)
        self.check(NOW + 2)
        self.assertEqual(len(self.forms()), 1)
        self.doc["drained"][old].append("vps-1")
        self.check(NOW + 3)
        self.assertIn("已在三节点排空", self.forms()[-1]["text"])

    def test_delivery_backoff_preserves_sent_state_and_never_stores_exception_text(self):
        self.doc.update(frozen=True)
        self.doc["events"] = [[NOW, "private upstream diagnostic"]]
        self.conn.getresponse.return_value = self.response(
            {"ok": False, "parameters": {"retry_after": 120}}, 429)
        with self.assertRaises(alert.DeliveryError):
            self.check()
        self.assertEqual(json.loads(self.notice.read_bytes())["sent"], {})
        self.check(NOW + 110)
        self.assertEqual(len(self.forms()), 1)
        self.conn.getresponse.return_value = self.response(self.reply)
        self.check(NOW + 121)
        self.assertEqual(len(self.forms()), 2)
        self.assertNotIn("private", str(self.forms()) + self.notice.read_text())
        self.conn.request.side_effect = OSError("sensitive URL must not leak")
        with self.assertRaises(alert.DeliveryError) as err:
            self.check(NOW + 2000)
        self.assertNotIn("sensitive", str(err.exception))
        self.assertNotIn("sensitive", self.notice.read_text())
        self.assertTrue(alert.read_json(self.notice)["uncertain"])
        self.check(NOW + 2031)
        self.assertEqual(len(self.forms()), 3)

    def test_reserved_before_send_and_only_explicit_refusal_restores_prior_state(self):
        prior = {"owner": "old", "seen": [3], "failures": 1, "retry": NOW}
        accepted = {"owner": "standby", "seen": [3, 4]}
        reservations = []
        self.conn.request.side_effect = lambda *a, **kw: reservations.append(alert.read_json(self.notice))
        self.conn.getresponse.return_value = self.response({"ok": False, "description": "private"}, 403)
        with self.assertRaises(alert.DeliveryError) as err:
            alert.deliver(self.files, self.notice, prior, accepted, "synthetic", NOW)
        self.assertTrue(err.exception.rejected)
        self.assertEqual(reservations, [dict(accepted, uncertain=True)])
        retry = alert.read_json(self.notice)
        self.assertEqual(retry, dict(prior, failures=2, retry=NOW + 60))
        self.conn.getresponse.return_value = self.response(self.reply)
        alert.deliver(self.files, self.notice, retry, accepted, "synthetic", NOW + 59)
        self.assertEqual(self.conn.request.call_count, 1)
        alert.deliver(self.files, self.notice, retry, accepted, "synthetic", NOW + 60)
        self.assertEqual(reservations, [dict(accepted, uncertain=True)] * 2)
        self.assertEqual(alert.read_json(self.notice), {"owner": "standby", "seen": [3, 4]})

    def test_uncertain_delivery_waits_for_normal_reminder_or_new_recovery_evidence(self):
        self.doc["frozen"] = True
        self.conn.getresponse.side_effect = TimeoutError("private reply")
        with self.assertRaises(alert.DeliveryError) as err:
            self.check()
        self.assertFalse(err.exception.rejected)
        self.assertNotIn("private", str(err.exception) + self.notice.read_text())
        reserved = alert.read_json(self.notice)
        self.assertEqual(reserved["sent"]["frozen"]["at"], NOW)
        self.assertTrue(reserved["uncertain"])
        self.conn.getresponse.side_effect = None
        self.check(NOW + 1799)
        self.assertEqual(len(self.forms()), 1)
        self.check(NOW + 1800)
        self.assertEqual(len(self.forms()), 2)
        self.assertNotIn("uncertain", alert.read_json(self.notice))
        self.doc["frozen"] = False
        self.heartbeat(NOW + 1801)
        self.conn.getresponse.return_value = self.response(dict(self.reply, message_thread_id=1))
        with self.assertRaises(alert.DeliveryError):
            self.check(NOW + 1802)
        self.assertEqual(alert.read_json(self.notice), {"sent": {}, "uncertain": True})
        self.check(NOW + 1832)
        self.assertEqual(len(self.forms()), 3)

    def test_crash_or_ambiguous_server_failure_cannot_trigger_a_blind_retry(self):
        self.doc["frozen"] = True
        self.conn.getresponse.side_effect = SystemExit()
        with self.assertRaises(SystemExit):
            self.check()
        self.assertTrue(alert.read_json(self.notice)["uncertain"])
        self.conn.getresponse.side_effect = None
        self.check(NOW + 60)
        self.assertEqual(len(self.forms()), 1)
        self.conn.getresponse.return_value = self.response({"ok": False}, 503)
        with self.assertRaises(alert.DeliveryError):
            self.check(NOW + 1800)
        self.check(NOW + 1860)
        self.assertEqual(len(self.forms()), 2)
        self.assertTrue(alert.read_json(self.notice)["uncertain"])

    def test_reservation_failure_prevents_network_activity(self):
        self.doc["frozen"] = True
        with patch.object(alert.os, "fsync", side_effect=OSError("disk unavailable")):
            with self.assertRaises(OSError):
                self.check()
        self.https.assert_not_called()

    def test_malformed_telemetry_cannot_leak_into_notifications(self):
        self.doc["live"]["version"] = "unsafe payload"
        self.check()
        self.assertNotIn("unsafe payload", str(self.forms()) + self.notice.read_text())
        self.assertIn("无法核实", self.forms()[0]["text"])

    def test_publish_and_standby_accept_only_the_controller_peer(self):
        with patch.object(alert.time, "time", return_value=NOW):
            alert.main(["--publish"])
        self.udp.bind.assert_called_once_with((alert.SOURCE, 0))
        self.udp.sendto.assert_called_once_with(self.packet(NOW, NOW - 1), alert.LISTENER)
        self.udp.reset_mock()
        self.udp.recvfrom.side_effect = [
            (self.packet(NOW), (alert.SOURCE, 34000)),
            (self.packet(NOW + 119), ("10.79.44.3", 34000)), TimeoutError(), StopIteration(),
        ]
        with patch.object(alert.time, "time", side_effect=[NOW, NOW + 119, NOW + 120]):
            with self.assertRaises(StopIteration):
                alert.main(["--standby"])
        self.udp.bind.assert_called_once_with(alert.LISTENER)
        self.assertEqual(alert.read_json(self.watch)["seen"], NOW)
        self.assertEqual(len(self.forms()), 1)
        self.assertIn("接管", self.forms()[0]["text"])
        self.assertIn(LIVE["version"], self.forms()[0]["text"])
        self.assertIn("发布控制权仍在旧 VPS", self.forms()[0]["text"])

    def test_heartbeat_carries_only_whitelisted_state_and_eligible_success(self):
        for changes, issues, version, success, expected, proof in [
            ({}, {}, "", NOW, "unknown", 0),
            ({"frozen": True}, {}, LIVE["version"], NOW, "frozen", 0),
            ({"running": {"id": "private"}}, {}, LIVE["version"], NOW, "running", 0),
            ({}, {"timer": "private"}, LIVE["version"], NOW, "warning", 0),
            ({"pending": LIVE}, {}, LIVE["version"], NOW, "queued", NOW),
            ({}, {}, LIVE["version"], 0, "checking", 0),
            ({}, {}, LIVE["version"], NOW, "ok", NOW),
        ]:
            with self.subTest(expected=expected):
                packet = alert.heartbeat(dict(self.doc, **changes), version, issues, success, NOW)
                self.assertNotIn(b"private", packet)
                sample = alert.sample(packet, NOW, {})
                self.assertEqual((sample["code"], sample["proof"]), (expected, proof))

    def test_bad_stale_future_and_replayed_packets_cannot_postpone_takeover(self):
        alert.watch(self.files, self.watch, NOW, self.packet(NOW))
        baseline = alert.read_json(self.watch)
        frame = self.packet(NOW + 20)
        for at, packet in [
            (NOW + 1, self.packet(NOW)), (NOW + 2, self.packet(NOW - 1)),
            (NOW + 20, self.packet(NOW + 4)), (NOW + 20, self.packet(NOW + 26)),
            (NOW + 20, self.packet(NOW + 20, NOW - 341)),
            (NOW + 20, self.packet(NOW + 20, NOW + 26)),
            (NOW + 20, frame.replace(b" ok ", b" frozen ")),
            (NOW + 20, frame.replace(b" ok ", b" unknown ")),
            (NOW + 20, frame.replace(b" ok ", b" bogus ")),
            (NOW + 20, frame.rsplit(b" ", 1)[0] + b" 0"),
            (NOW + 20, frame + b"\nprivate"), (NOW + 20, b"\xff" * 129),
        ]:
            with self.subTest(at=at, packet=packet):
                alert.watch(self.files, self.watch, at, packet)
                self.assertEqual(alert.read_json(self.watch), baseline)
        alert.watch(self.files, self.watch, NOW + 119)
        self.https.assert_not_called()
        alert.watch(self.files, self.watch, NOW + 120)
        self.assertEqual(len(self.forms()), 1)
        self.assertNotIn("private", str(self.forms()))

    def test_flapping_does_not_repeat_takeover_and_recovery_requires_stable_new_success(self):
        alert.watch(self.files, self.watch, NOW)
        outage = NOW + 120
        alert.watch(self.files, self.watch, outage)
        alert.watch(self.files, self.watch, outage + 10, self.packet(outage + 10))
        alert.watch(self.files, self.watch, outage + 135)
        alert.watch(self.files, self.watch, outage + 140, self.packet(outage + 140))
        alert.watch(self.files, self.watch, outage + 170, self.packet(outage + 170, outage + 5))
        warning = alert.heartbeat(self.doc, LIVE["version"], {"timer": "private"}, 0, outage + 175)
        alert.watch(self.files, self.watch, outage + 175, warning)
        alert.watch(self.files, self.watch, outage + 195, self.packet(outage + 195))
        new = "v1.0.0-20261227-bbbbbbbb"
        for t in (220, 244):
            alert.watch(self.files, self.watch, outage + t, self.packet(outage + t, version=new))
        self.assertEqual(len(self.forms()), 1)
        self.assertEqual(alert.read_json(self.watch)["outage"], outage)
        for t in (245, 260):
            alert.watch(self.files, self.watch, outage + t, self.packet(outage + t, version=new))
        self.assertEqual(len(self.forms()), 2)
        self.assertIn("已恢复", self.forms()[-1]["text"])
        self.assertIn(new, self.forms()[-1]["text"])
        self.assertEqual(alert.read_json(self.watch)["outage"], 0)

    def test_standby_restarts_do_not_repeat_unconfirmed_outage_or_recovery(self):
        self.conn.getresponse.side_effect = TimeoutError("private")
        self.udp.recvfrom.side_effect = [TimeoutError(), TimeoutError(), StopIteration()]
        with patch.object(alert.time, "time", side_effect=[NOW, NOW + 120]):
            with self.assertRaises(StopIteration), contextlib.redirect_stderr(io.StringIO()) as errors:
                alert.main(["--standby"])
        self.assertTrue(alert.read_json(self.watch)["uncertain"])
        self.assertNotIn("private", errors.getvalue() + self.watch.read_text())
        peer = (alert.SOURCE, 34000)
        self.udp.recvfrom.side_effect = [
            TimeoutError(), (self.packet(NOW + 320), peer), (self.packet(NOW + 350), peer), StopIteration(),
        ]
        with patch.object(alert.time, "time", side_effect=[NOW + 310, NOW + 320, NOW + 350]):
            with self.assertRaises(StopIteration), contextlib.redirect_stderr(io.StringIO()):
                alert.main(["--standby"])
        self.assertEqual(alert.read_json(self.watch)["outage"], 0)
        self.assertTrue(alert.read_json(self.watch)["uncertain"])
        self.udp.recvfrom.side_effect = [(self.packet(NOW + 380), peer), StopIteration()]
        with patch.object(alert.time, "time", return_value=NOW + 380), self.assertRaises(StopIteration):
            alert.main(["--standby"])
        self.assertEqual(len(self.forms()), 2)
        self.assertIn("接管", self.forms()[0]["text"])
        self.assertIn("已恢复", self.forms()[1]["text"])

    def test_new_incident_during_failback_invalidates_prior_success(self):
        alert.watch(self.files, self.watch, NOW)
        alert.watch(self.files, self.watch, NOW + 120)
        alert.watch(self.files, self.watch, NOW + 150, self.packet(NOW + 150, NOW + 140))
        warning = alert.heartbeat(self.doc, LIVE["version"], {"timer": "private"}, 0, NOW + 180)
        alert.watch(self.files, self.watch, NOW + 180, warning)
        for t in (210, 240):
            alert.watch(self.files, self.watch, NOW + t, self.packet(NOW + t, NOW + 140))
        self.assertEqual(len(self.forms()), 1)
        alert.watch(self.files, self.watch, NOW + 270, self.packet(NOW + 270, NOW + 260))
        self.assertEqual(len(self.forms()), 2)

    def test_pre_request_failure_retries_but_ambiguous_outage_waits_for_followup(self):
        alert.watch(self.files, self.watch, NOW)
        self.conn.connect.side_effect = OSError("private")
        with self.assertRaises(alert.DeliveryError):
            alert.watch(self.files, self.watch, NOW + 120)
        self.conn.request.assert_not_called()
        self.conn.connect.side_effect = None
        self.conn.getresponse.side_effect = TimeoutError()
        with self.assertRaises(alert.DeliveryError):
            alert.watch(self.files, self.watch, NOW + 150)
        self.conn.getresponse.side_effect = None
        alert.watch(self.files, self.watch, NOW + 1949)
        self.assertEqual(len(self.forms()), 1)
        alert.watch(self.files, self.watch, NOW + 1950)
        self.assertIn("仍未恢复", self.forms()[1]["text"])
        alert.watch(self.files, self.watch, NOW + 4000)
        self.assertEqual(len(self.forms()), 2)

    def test_unavailable_listener_and_extended_freeze_rearm_without_false_success(self):
        alert.watch(self.files, self.watch, NOW, bound=False)
        alert.watch(self.files, self.watch, NOW + 120, bound=False)
        self.assertIn("无法监听", self.forms()[0]["text"])
        for t in (150, 180, 210, 240, 270):
            packet = alert.heartbeat(dict(self.doc, frozen=True), LIVE["version"], {}, 0, NOW + t)
            alert.watch(self.files, self.watch, NOW + t, packet)
        self.assertEqual(len(self.forms()), 2)
        self.assertIn("仅确认监控链路", self.forms()[1]["text"])
        self.assertNotIn("🟢", self.forms()[1]["text"])
        alert.watch(self.files, self.watch, NOW + 390)
        self.assertIn("已接管", self.forms()[2]["text"])

    def test_standby_retries_explicit_rate_limit_only_when_due(self):
        alert.watch(self.files, self.watch, NOW)
        self.conn.getresponse.return_value = self.response({"parameters": {"retry_after": 80}}, 429)
        with self.assertRaises(alert.DeliveryError):
            alert.watch(self.files, self.watch, NOW + 120)
        self.assertEqual(alert.read_json(self.watch)["outage"], 0)
        self.conn.getresponse.return_value = self.response(self.reply)
        alert.watch(self.files, self.watch, NOW + 199)
        self.assertEqual(len(self.forms()), 1)
        alert.watch(self.files, self.watch, NOW + 200)
        alert.watch(self.files, self.watch, NOW + 350)
        self.assertEqual(len(self.forms()), 2)
        self.assertEqual(alert.read_json(self.watch)["outage"], NOW + 200)
        self.assertNotIn("retry", alert.read_json(self.watch))

    def test_missing_wireguard_never_blocks_primary_telegram_alert_or_recovery(self):
        self.doc["frozen"] = True
        self.write("journal", self.doc)
        self.udp.bind.side_effect = OSError("private")
        with patch.object(alert.time, "time", return_value=NOW), contextlib.redirect_stderr(io.StringIO()) as errors:
            alert.main(["--publish"])
        self.assertNotIn("private", errors.getvalue())
        self.assertIn("冻结", self.forms()[0]["text"])
        self.udp.bind.side_effect = None
        self.udp.sendto.side_effect = OSError("private")
        self.doc["frozen"] = False
        self.write("journal", self.doc)
        self.heartbeat(NOW + 30)
        with patch.object(alert.time, "time", return_value=NOW + 30), contextlib.redirect_stderr(io.StringIO()) as errors:
            alert.main(["--publish"])
        self.assertNotIn("private", errors.getvalue())
        self.assertEqual(len(self.forms()), 2)
        self.assertIn("已恢复", self.forms()[1]["text"])


if __name__ == "__main__":
    unittest.main()
