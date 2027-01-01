import unittest

from daily import consistent, observation


class BackupTest(unittest.TestCase):
    def test_quorum_and_local_role_must_match(self):
        fields = dict(tcp_port="26380", loading="0", aof_enabled="1", aof_last_write_status="ok",
                      rdb_last_bgsave_status="ok", master_failover_state="no-failover",
                      role="master", run_id="B", min_slaves_good_slaves="1", master_repl_offset="100",
                      master_replid="stream")
        leader = (3, "b", "B")
        first = observation("b", leader, fields)
        consistent(first, observation("b", leader, dict(fields, master_repl_offset="101")))
        follower = dict(fields, role="slave", master_host="a", master_port="26380",
                        master_link_status="up", master_sync_in_progress="0", slave_priority="100",
                        slave_read_only="1", master_last_io_seconds_ago="2", slave_repl_offset="100")
        remote = (4, "a", "A")
        second = observation("b", remote, follower)
        for changed in [second, observation("b", (5, "b", "B"), fields),
                        observation("b", leader, dict(fields, master_repl_offset="99")),
                        observation("b", leader, dict(fields, master_replid="different"))]:
            with self.assertRaises(RuntimeError):
                consistent(first, changed)
        for target, sample in [(leader, follower), (remote, fields), ((3,"b","new"), fields),
                               (leader, dict(fields, aof_last_write_status="err")),
                               (leader, dict(fields, min_slaves_good_slaves="0")),
                               (remote, dict(follower, master_last_io_seconds_ago="6")),
                               (remote, dict(follower, master_sync_in_progress="1")),
                               (remote, dict(follower, master_host="c"))]:
            with self.assertRaises(RuntimeError):
                observation("b", target, sample)
