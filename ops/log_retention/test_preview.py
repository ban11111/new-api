import json
import os
import subprocess
import unittest
import uuid
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch

from capacity import assess, DAY, GIB, report
from preview import preview_sql


class PreviewTests(unittest.TestCase):
    def test_invalid_windows(self):
        for value in (0, -1, 36501, "1; SELECT 1", True):
            with self.assertRaises(ValueError):
                preview_sql(audit=value)

    def test_disk(self):
        for free, level in ((31, 0), (30, 70), (15, 85), (5, 95)):
            self.assertEqual(assess([], 0, 100 * GIB, free * GIB)["level"], level)
        self.assertEqual(assess([], 0, 20 * GIB, 10 * GIB)["level"], 70)
        for days, level in ((14, 70), (7, 85), (2, 95)):
            state = assess([[0, (days + 3) * GIB * 10]], 3 * DAY,
                           200 * GIB, days * GIB * 10)
            self.assertEqual(state["level"], level)
            self.assertEqual(state["days_left"], days)
        for age, free in ((2, 90), (8, 90), (4, 110)):
            state = assess([[0, 100 * GIB]], age * DAY, 200 * GIB, free * GIB)
            self.assertIsNone(state["days_left"])

    @patch("capacity.shutil.disk_usage")
    def test_notifications(self, usage):
        with TemporaryDirectory() as directory:
            disk = Path(directory)
            path = disk / "state.json"
            sender = Mock(side_effect=[RuntimeError(), None, None, None])
            usage.return_value = (100 * GIB, 90 * GIB, 10 * GIB)
            self.assertFalse(report(path, disk, disk, sender))
            self.assertTrue(report(path, disk, disk, sender))
            self.assertTrue(report(path, disk, disk, sender))
            self.assertEqual(sender.call_count, 2)
            self.assertIn("高风险", sender.call_args.args[1])
            usage.return_value = (100 * GIB, 99 * GIB, GIB)
            self.assertTrue(report(path, disk, disk, sender))
            self.assertIn("紧急", sender.call_args.args[1])
            usage.return_value = (100 * GIB, 10 * GIB, 90 * GIB)
            self.assertTrue(report(path, disk, disk, sender))
            self.assertIn("已恢复", sender.call_args.args[1])
            self.assertEqual(sender.call_count, 4)

    @unittest.skipUnless(os.getenv("PREVIEW_TEST_CONTAINER"), "requires isolated Postgres")
    def test_postgres(self):
        # Use only a new database inside a disposable, network-isolated cluster.
        cmd = ["docker", "exec", "-i", os.environ["PREVIEW_TEST_CONTAINER"],
               "psql", "-XqAt", "-U", "postgres", "-v", "ON_ERROR_STOP=1"]
        setup = """
CREATE DATABASE preview_fixture;
\\connect preview_fixture
CREATE TABLE logs(type int, created_at bigint, quota bigint, prompt_tokens bigint, completion_tokens bigint);
CREATE TABLE audit_logs(created_at bigint);
CREATE TABLE perf_metrics(bucket_ts bigint);
CREATE ROLE preview_reader;
GRANT SELECT ON logs,audit_logs,perf_metrics TO preview_reader;
SELECT floor(extract(epoch FROM now()))::bigint AS ts \\gset
INSERT INTO logs SELECT k, :ts - 91*86400, 11, 12, 13 FROM unnest(ARRAY[1,2,5,6,99]) k;
INSERT INTO logs VALUES (2,:ts,99,98,97),(2,0,10,9,8);
INSERT INTO audit_logs VALUES (:ts-366*86400),(:ts-200*86400),(:ts-365*86400);
INSERT INTO perf_metrics VALUES (:ts-91*86400),(:ts);
SET ROLE preview_reader;
"""
        snapshot = """
SELECT json_build_array((SELECT jsonb_agg(l ORDER BY type,created_at) FROM logs l),
 (SELECT jsonb_agg(created_at ORDER BY created_at) FROM audit_logs),
 (SELECT jsonb_agg(bucket_ts ORDER BY bucket_ts) FROM perf_metrics));
"""
        sql = setup + snapshot + preview_sql() + preview_sql(audit=180) + snapshot
        sql = sql.replace("floor(extract(epoch FROM now()))", "2000000000")
        suffix = uuid.uuid4().hex
        sql = sql.replace("preview_fixture", "fixture_" + suffix).replace("preview_reader", "reader_" + suffix)
        output = subprocess.check_output(cmd, input=sql, text=True)
        before, report, shorter, after = map(json.loads, output.splitlines())
        self.assertEqual(before, after)
        self.assertTrue(report["read_only"])
        self.assertEqual(report["audit"], {"rows": 3, "older": 1})
        self.assertEqual(shorter["audit"]["older"], 3)
        self.assertEqual(report["metrics"], {"rows": 2, "older": 1})
        rows = {r["kind"]: r for r in report["logs"]}
        self.assertEqual(set(rows), {"topup", "refund", "other", "consumption", "error"})
        self.assertEqual(set(report["protected_without_expiry"]), {"topup", "refund", "other"})
        self.assertEqual(rows["consumption"], dict(kind="consumption", rows=3,
                         older_than_usage_window=1, older_quota=11, older_input=12, older_output=13))
