import json
import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

from test_trio_stage import generation
from traffic import Unsafe
import trio_snapshot as snapshot


class MigrationSnapshotTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.enterContext(patch.object(snapshot, "STORE", self.root))
        self.release = dict(generation(), mandatory=True)
        self.approval = self.enterContext(patch.object(snapshot, "approved", return_value=self.release))
        self.writer = dict(cluster="7534347160123456789", timeline=4, lsn="A/10000",
                           started="1798502000123456")
        self.proof = dict(self.writer, at=int(time.time()), nonce="a" * 32)
        self.primary = self.enterContext(patch.object(snapshot, "writer", return_value=(self.writer, "A/10000")))
        self.replica = self.enterContext(patch.object(snapshot, "standby",
                                                     return_value=("1798503000456789", "A/10000")))
        self.capture = self.enterContext(patch.object(snapshot, "capture", side_effect=self.fixture))

    def fixture(self, path):
        path.write_bytes(b"age-encryption.org/v1\n" + b"X" * 1000)
        path.chmod(0o600)
        return "b" * 64

    def test_repeat_same_attempt_only_and_independent_drills(self):
        proof = self.proof
        official = snapshot.preflight(self.release, proof)
        self.assertEqual(snapshot.preflight(self.release, proof), official)
        self.assertEqual(self.capture.call_count, 1)
        self.assertTrue(snapshot.confirm(self.release, proof, official))
        for i in range(1, 5):
            next_proof = dict(proof, nonce=f"{i:032x}")
            receipt = snapshot.preflight(self.release, next_proof, drill=True)
            self.assertTrue(snapshot.confirm(self.release, next_proof, receipt, drill=True))
            with self.assertRaises(Unsafe):
                snapshot.confirm(self.release, next_proof, receipt)
        self.assertEqual(len(list((self.root / "drill").glob("*.dump.age"))), 1)
        self.assertEqual(len(list((self.root / "drill").glob("*.json"))), 4)
        self.assertEqual(snapshot.verify(self.release, proof), official)
        self.assertEqual(len(list((self.root / "official").glob("*.json"))), 1)

    def test_keep_last_three_encrypted_snapshots_and_all_receipts(self):
        records = []
        for i in range(5):
            proof = dict(self.proof, nonce=f"{i:032x}")
            records.append(snapshot.preflight(self.release, proof))
        folder = self.root / "official"
        files = sorted(folder.glob("*.dump.age"))
        self.assertEqual([p.name[:10] for p in files], ["0000000003", "0000000004", "0000000005"])
        self.assertEqual([json.loads(p.read_bytes()) for p in sorted(folder.glob("*.json"))], records)
        with self.assertRaises(Unsafe):
            snapshot.preflight(self.release, records[0]["proof"])
        files[0].write_bytes(b"broken")
        with self.assertRaises(Unsafe):
            snapshot.verify(self.release, records[-1]["proof"])
        with self.assertRaises(Unsafe):
            snapshot.preflight(self.release, self.proof)
        self.assertEqual(self.capture.call_count, 5)

    def test_replica_restart_or_export_failure_never_commits(self):
        self.replica.side_effect = [("1798503000456789", "A/10000"), ("1798503000456799", "A/10000")]
        with self.assertRaises(Unsafe):
            snapshot.preflight(self.release, self.proof)
        self.replica.side_effect = None
        self.capture.side_effect = OSError("failed export")
        with self.assertRaises(OSError):
            snapshot.preflight(self.release, self.proof)
        self.assertFalse(list(self.root.rglob("*.json")))
        self.assertFalse(list(self.root.rglob("*.dump.age")))

    def test_replay_or_identity_mismatch_blocks_export(self):
        self.replica.side_effect = Unsafe("no replica")
        with self.assertRaises(Unsafe):
            snapshot.preflight(self.release, self.proof)
        for proof in (dict(self.proof, at=self.proof["at"] - 180),
                      dict(self.proof, at=self.proof["at"] + 70),
                      dict(self.proof, nonce="../invalid"), dict(self.proof, timeline=True),
                      dict(self.proof, lsn="0/0"), dict(self.proof, lsn="1/FFFFFFFFF")):
            with self.assertRaises(Unsafe):
                snapshot.preflight(self.release, proof)
        self.capture.assert_not_called()

    def test_old_proof_wrong_receipt_and_writer_restart_are_rejected(self):
        receipt = snapshot.preflight(self.release, self.proof)
        for changed in (dict(receipt, release="f" * 64), dict(receipt, replay="9/FFFFFFFE"),
                        dict(receipt, proof=dict(self.proof, nonce="c" * 32)),
                        dict(receipt, sha256="x" * 64), dict(receipt, created=self.proof["at"] - 120)):
            with self.assertRaises(Unsafe):
                snapshot.confirm(self.release, self.proof, changed)
        for changed in (dict(self.writer, cluster="7534347160123456790"),
                        dict(self.writer, timeline=5), dict(self.writer, started="1798503000123456"),
                        dict(self.writer, lsn="A/FF")):
            self.primary.return_value = changed, "A/10000"
            with self.assertRaises(Unsafe):
                snapshot.confirm(self.release, self.proof, receipt)
        self.primary.side_effect = TimeoutError("writer unavailable")
        with self.assertRaises(TimeoutError):
            snapshot.confirm(self.release, self.proof, receipt)
        self.approval.return_value = generation(23500)
        with self.assertRaises(Unsafe):
            snapshot.verify(self.release, self.proof)

    def test_nonmandatory_release_only_allows_drill(self):
        release = generation()
        self.approval.return_value = release
        with self.assertRaises(Unsafe):
            snapshot.preflight(release, self.proof)
        snapshot.preflight(release, self.proof, drill=True)
        self.assertFalse((self.root / "official").exists())


class ReplicaBarrierTest(unittest.TestCase):
    def test_reverse_export_requires_matching_writer_and_synchronous_sender(self):
        proof = dict(cluster="7534347160123456789", timeline=4, lsn="A/10000", started="1798503000456789")
        with patch.object(snapshot.os.path, "lexists", return_value=True), patch.object(
                snapshot, "query", return_value=["f"]), patch.object(snapshot, "writer") as read:
            read.return_value = (proof, proof["lsn"], "1798503000456790")
            self.assertEqual(snapshot.standby(proof), ("1798503000456790", proof["lsn"]))
            for wrong in (dict(proof, timeline=5), dict(proof, started="1798503000456790")):
                read.return_value = (wrong, proof["lsn"], "1798503000456790")
                with self.assertRaises(Unsafe):
                    snapshot.standby(proof)
            read.return_value = (proof, "A/FFFF", "1798503000456790")
            with self.assertRaises(Unsafe):
                snapshot.standby(proof)

    def test_requires_same_timeline_covered_database_and_streaming_replay(self):
        proof = dict(cluster="7534347160123456789", timeline=4, lsn="A/10000")
        row = [proof["cluster"], "4", "1798503000456789", "t", "t", "t", "4", "A/10001", "A/10000"]
        with patch.object(snapshot, "query") as read:
            for index, value in ((0, "7534347160123456780"), (1, "3"), (3, "f"),
                                 (4, "f"), (5, "f"), (6, "5"), (7, "A/FFFF"), (8, "A/FFFF")):
                wrong = row.copy()
                wrong[index] = value
                read.return_value = wrong
                with self.assertRaises(Unsafe):
                    snapshot.standby(proof)
            read.return_value = row
            self.assertEqual(snapshot.standby(proof), (row[2], row[-1]))


if __name__ == "__main__":
    unittest.main()
