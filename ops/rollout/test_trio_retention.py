"""Keep originals and pin shared jobs even after several same-SHA rehearsals."""

import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from traffic import Unsafe
from trio_manifest import HOSTS, key, target
import trio_retention as retention
import trio_stage as stage


SG = HOSTS[0]


def generation(i):
    ports = (retention.BASE_PORTS if i == 0 else
             {host: 23030 + 100 * i + offset for offset, host in enumerate(HOSTS)})
    containers = {host: f"xingzhi-release-{p}" for host, p in ports.items()}
    if not i:
        containers[SG] = "xingzhi-rapid-web-22494"
    sha = str(i) * 40
    return dict(
        schema=3, sha=sha, version="v1.0.0-20261226-" + sha[:8], digest=str(i) * 64,
        mandatory=False, jobs={"worker": "0" * 40, "reader": "0" * 40},
        assets={"/static/js/current.js": "3" * 64}, compatible=[],
        image="sha256:" + str(i) * 64, ports=ports,
        ips={host: stage.pool(host)[i] for host in HOSTS}, containers=containers,
    )


class RetentionTests(unittest.TestCase):
    def setUp(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.approvals = root / "approved"
        self.approvals.mkdir(mode=0o700)
        self.legacy = root / "releases"
        self.store = self.legacy / "trio"
        self.store.mkdir(parents=True, mode=0o700)
        self.baseline, self.old, self.previous, self.live = map(generation, range(4))
        self.keep = [self.live, self.previous, self.baseline]
        self.item = target(self.old, SG)
        for record in self.keep + [self.old]:
            self.approve(record)
        self.cid = "f" * 64
        self.other = "d" * 64
        self.exists = self.image_present = True
        self.refs = []
        self.deleted = []
        self.route = dict(active=self.live["ports"][SG], withdrawn=False, requests={})
        self.former = dict(Id=self.cid, Image=self.old["image"],
                           Config={"Labels": {stage.GENERATION: key(self.old)}},
                           State={"Running": False, "Status": "exited", "Pid": 0,
                                  "ExitCode": 0, "OOMKilled": False},
                           HostConfig={"RestartPolicy": {"Name": "no"}})
        archive = self.store / (key(self.old) + "-" + str(self.item["port"]) + "-"
                                + hashlib.sha256(b"record").hexdigest() + ".tar")
        self.image = self.store / ("image-" + self.old["image"][7:] + "-"
                                   + hashlib.sha256(b"layers").hexdigest() + ".tar")
        self.archive = archive
        for path, content in ((archive, b"record"), (self.image, b"layers")):
            path.write_bytes(content)
            path.chmod(0o600)
        for module in (retention, stage):
            self.enterContext(patch.object(module, "ROOT", root))
            self.enterContext(patch.object(module, "approved",
                                           side_effect=lambda k: json.loads((self.approvals / k).read_bytes())))
        self.enterContext(patch.object(stage, "LEGACY", self.legacy))
        self.enterContext(patch.object(stage, "STORE", self.store))
        self.enterContext(patch.object(stage, "bridge", return_value={"Containers": {}}))
        self.enterContext(patch.object(stage, "docker", side_effect=self.docker))
        self.enterContext(patch.object(stage, "archive", return_value=stage.checksum(archive)))
        self.enterContext(patch.object(stage, "image_reference", return_value={"path": str(self.image)}))
        self.enterContext(patch.object(stage, "identity", side_effect=self.identity))
        self.enterContext(patch.object(retention, "control", return_value=self.route))

    def approve(self, record):
        path = self.approvals / key(record)
        path.write_bytes(stage.encode(record))
        path.chmod(0o600)

    def identity(self, name, item):
        if item["port"] == self.live["ports"][SG]:
            return {"State": {"Running": True, "Health": {"Status": "healthy"}}}
        return self.former

    def docker(self, *args, **kwargs):
        if args[:2] == ("ps", "-aq"):
            references = self.refs if "--filter" in args else [self.other]
            return "\n".join(references + ([self.cid] if self.exists else []))
        if args[:2] == ("image", "ls"):
            return self.old["image"] if self.image_present else ""
        if args[:2] == ("image", "inspect"):
            labels = {"org.opencontainers.image.revision": self.old["sha"],
                      "org.opencontainers.image.version": self.old["version"]}
            return json.dumps([dict(Id=self.old["image"], Config={"Labels": labels},
                                    RepoTags=["xingzhi:" + self.old["version"]])])
        if args[:2] == ("inspect", "-f"):
            return "\n".join("null" for _ in args[3:])
        if args == ("rm", self.cid):
            self.exists = False
        elif args == ("image", "rm", "--no-prune", self.old["image"]):
            self.image_present = False
        else:
            self.fail(args)
        self.deleted.append(args)
        return ""

    def test_retired_pair_excludes_current_and_rollback(self):
        import trio_pair as pair
        import trio_worker as worker

        root = self.approvals.parent
        (root / "pairs").mkdir()
        marker, receipt = root / "marker", root / "receipt"
        self.enterContext(patch.object(worker, "MARKER", marker))
        self.enterContext(patch.object(pair, "RECEIPT", receipt))
        parked = self.enterContext(patch.object(worker, "verify_parked"))
        self.old.update(catalog_sha256="3"*64, billing_sha256="4"*64, routes_sha256="5"*64)
        identifier = key(self.old)
        members = {host: dict(host=host, release=identifier, id=str(i+1)*64, ip=stage.pool(host)[6])
                   for i, host in enumerate(HOSTS[:2])}
        current = dict(host=SG, release=key(self.live), id=self.other, ip=stage.pool(SG)[7])
        for path, data in ((root / "pairs" / identifier, dict(session="f"*32, live=identifier, members=members)),
                           (marker, current), (receipt, dict(members={SG: current}))):
            path.write_bytes(stage.encode(data))
            path.chmod(0o600)
        self.assertEqual(retention.retired_worker(SG, self.old, self.keep), members[SG]["id"])
        parked.assert_called_once_with(members[SG], self.old)
        with self.assertRaises(Unsafe):
            retention.retired_worker(SG, self.old, self.keep + [self.old])
        marker.write_bytes(stage.encode(members[SG]))
        with self.assertRaises(Unsafe):
            retention.retired_worker(SG, self.old, self.keep)

    def test_only_full_receipt_releases_address_and_approval_survives(self):
        plan = retention.plan(SG, self.item, self.keep)
        self.assertEqual(self.deleted, [])
        self.assertTrue(plan["remove_image"])
        self.assertIn(self.item["ips"][SG], stage.occupied(SG))
        self.assertEqual(plan, retention.prune(SG, self.item, self.keep))
        self.assertEqual(plan, retention.prune(SG, self.item, self.keep))
        self.assertEqual(len(self.deleted), 2)
        self.assertFalse(self.archive.exists())
        self.assertFalse(self.image.exists())
        self.assertTrue((self.approvals / key(self.old)).is_file())
        free = stage.occupied(SG)
        self.assertNotIn(self.item["ips"][SG], free)
        self.assertIn(self.live["ips"][SG], free)
        with self.assertRaisesRegex(Unsafe, "reclaimed generation"):
            stage.occupied(SG, staging=key(self.old))

    def test_sharing_or_legacy_backup_prevents_image_deletion(self):
        self.refs = [self.other]
        self.assertFalse(retention.plan(SG, self.item, self.keep)["remove_image"])
        self.refs = []
        original = self.legacy / (self.item["sha"] + "-original.tar")
        original.write_bytes(b"legacy")
        self.assertFalse(retention.prune(SG, self.item, self.keep)["remove_image"])
        self.assertTrue(original.is_file() and self.image.is_file())
        self.assertEqual(self.deleted, [("rm", self.cid)])

    def test_baseline_trial_job_pin_and_missing_live_are_protected(self):
        for forbidden in self.keep:
            with self.assertRaises(Unsafe):
                retention.plan(SG, target(forbidden, SG), self.keep)
        trial = dict(self.old, sha=self.baseline["sha"], version=self.baseline["version"],
                     image=self.baseline["image"])
        self.approve(trial)
        with self.assertRaises(Unsafe):
            retention.plan(SG, target(trial, SG), self.keep)
        for role in ("reader", "worker"):
            keep = generation(4)
            keep["jobs"][role] = self.item["sha"]
            self.approve(keep)
            with self.assertRaisesRegex(Unsafe, "protected release"):
                retention.plan(SG, self.item, self.keep + [keep])
        for missing in (self.live, self.baseline):
            with self.assertRaises(Unsafe):
                retention.plan(SG, self.item, [x for x in self.keep if x != missing])
        self.assertFalse(self.deleted)

    def test_in_flight_or_unmanaged_web_is_not_reclaimed(self):
        self.route["requests"] = {str(self.item["port"]): 1}
        with self.assertRaises(Unsafe):
            retention.prune(SG, self.item, self.keep)
        self.route["requests"] = {}
        self.former["Config"]["Labels"] = {}
        with self.assertRaises(Unsafe):
            retention.prune(SG, self.item, self.keep)
        self.assertEqual(self.deleted, [])

    def test_interrupted_cleanup_does_not_free_ip_and_is_resumable(self):
        with patch.object(retention, "forget", side_effect=OSError("simulated interruption")):
            with self.assertRaises(OSError):
                retention.prune(SG, self.item, self.keep)
        self.assertIn(self.item["ips"][SG], stage.occupied(SG))
        self.assertFalse(retention.reclaimed(SG, self.old))
        retention.prune(SG, self.item, self.keep)
        self.assertTrue(retention.reclaimed(SG, self.old))
        self.assertEqual(len(self.deleted), 2)

    def test_corrupt_archives_block_cleanup_before_docker_changes(self):
        self.image.write_bytes(b"unexpected")
        with self.assertRaises(Unsafe):
            retention.prune(SG, self.item, self.keep)
        self.assertEqual(self.deleted, [])


if __name__ == "__main__":
    unittest.main()
