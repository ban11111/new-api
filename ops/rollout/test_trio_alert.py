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

    def test_malformed_telemetry_cannot_leak_into_notifications(self):
        self.doc["live"]["version"] = "unsafe payload"
        self.check()
        self.assertNotIn("unsafe payload", str(self.forms()) + self.notice.read_text())
        self.assertIn("无法核实", self.forms()[0]["text"])


if __name__ == "__main__":
    unittest.main()
