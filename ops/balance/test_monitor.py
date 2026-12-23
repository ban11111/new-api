import tempfile
from pathlib import Path
import unittest
from unittest.mock import patch

import inventory_topic
import monitor as m


class Monitor(unittest.TestCase):
    def test_inventory_topic_unknown_result_blocks_duplicate(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(inventory_topic, "request") as send:
            path = Path(tmp) / "inventory.json"
            path.write_text('["fixture", "-12"]')
            group = {"ok": True, "result": {"id": -12, "title": "星织", "is_forum": True}}
            send.side_effect = [group, TimeoutError(), group]
            with self.assertRaises(TimeoutError):
                inventory_topic.provision(path)
            with self.assertRaises(FileExistsError):
                inventory_topic.provision(path)
            self.assertEqual(send.call_count, 3)
            self.assertEqual(send.call_args_list[1].kwargs["form"], {"name": "库存告警", "chat_id": "-12"})

    def test_only_live_platforms_hand_over(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(m, "ROOT", Path(tmp)), \
                patch.object(m, "STATE", Path(tmp) / "history"), patch("sys.argv", ["monitor", "--run"]), \
                patch.object(m, "keys", return_value={(3, "https://api.aiand.com"): "fixture"}), \
                patch.object(m, "managed_origins", return_value={"https://" + host for _, host, _, _ in m.SOURCES.values() if host != "api.aiand.com"}), \
                patch.object(m, "balance", return_value=50) as balance, patch.object(m, "check") as check:
            (Path(tmp) / "inventory-enabled").touch()
            self.assertEqual(m.main(), 0)
            balance.assert_called_once_with("api.aiand.com", "fixture")
            self.assertEqual(check.call_args.args[1], "AiAnd")

    def test_telegram_topic(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(m, "ROOT", Path(tmp)), patch.object(m, "request") as send:
            auth = Path(tmp) / "email-auth"
            auth.mkdir()
            (auth / "text-alert.json").write_text('["fixture", "-1"]')
            send.return_value = {"ok": True}
            m.notify("old")
            self.assertEqual(send.call_args.kwargs["form"], {"chat_id": "-1", "text": "old"})
            (auth / "text-alert.json.topic").write_text('{"chat_id":-456,"message_thread_id":3}')
            send.return_value["result"] = {"chat": {"id": -456}, "message_thread_id": 3}
            m.notify("check")
            self.assertEqual(send.call_args.kwargs["form"], {"chat_id": -456, "message_thread_id": 3, "text": "check"})

    def test_floor_escalation_cooldown_and_recovery(self):
        state, sent = {}, []
        for i, value in enumerate([13, 12, 12, 6, 0, 100]):
            m.check(state, '云趣', value, i * 600, sent.append)
        self.assertEqual(len(sent), 4)
        for message, label in zip(sent, ['偏低', '紧急', '耗尽', '正常']):
            self.assertIn(label, message)

    def test_refill_does_not_mask_spike_and_accounts_are_independent(self):
        a, b = {}, {}
        for when, amount in [(0, 60), (600, 50), (1200, 55)]:
            level, _ = m.evaluate(a, when, amount, 2)
        self.assertEqual(level, '偏低')
        self.assertEqual(m.evaluate(b, 1200, 55, 2)[0], '正常')
        self.assertEqual(m.evaluate(a, 5400, 55, 2)[0], '正常')

    def test_daily_and_weekly(self):
        state = {}
        m.evaluate(state, 0, 100, 2)
        self.assertEqual(m.evaluate(state, 86400, 60, 2)[0], '偏低')
        self.assertEqual(m.evaluate(state, 172800, 60, 2)[0], '偏低')
        self.assertEqual(m.evaluate(state, 864000, 60, 2)[0], '正常')

    def test_missing_is_not_zero(self):
        state, sent = {}, []
        for i, value in enumerate([None, None, None, None, 100]):
            m.check(state, 'AiAnd', value, i * 600, sent.append)
        self.assertEqual(len(sent), 2)
        self.assertIn('查询失败', sent[0])
        self.assertIn('正常', sent[1])
        self.assertEqual(state['samples'], [[2400, 100]])

    def test_invalid_readings(self):
        for data in [{'remaining': 'nan'}, {'remaining': 0, 'isValid': False}, {'balance': True}]:
            with patch.object(m, 'request', return_value=data), self.assertRaises(ValueError):
                m.balance('kumoapi.com', 'fixture')

    def test_delivery_failure_retries(self):
        state, sent = {}, []
        with self.assertRaises(ValueError):
            m.check(state, 'TNT', 0, 0, int)
        m.check(state, 'TNT', 0, 600, sent.append)
        self.assertEqual(len(sent), 1)
