"""A Web update must never duplicate the worker, reader, or delivery owner."""

import contextlib
import copy
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import call, patch

import trio_jobs as jobs
from traffic import Unsafe


OLD = "a" * 40
NEW = "b" * 40
READ = "c" * 40


def build(sha):
    return {"sha": sha, "version": "v1.0.0-20261226-" + sha[:8],
            "digest": sha[0] * 64, "image": "sha256:" + sha[0] * 64}


def record(sha):
    return dict(build(sha), jobs={"worker": sha, "reader": READ})


def container(sha, status):
    name = jobs.worker_name(sha)
    running = status == "running"
    return {
        "Name": "/" + name,
        "Id": sha[0] * 64,
        "State": {"Status": status, "Running": running, "ExitCode": 0, "OOMKilled": False,
                  "Pid": 128 if running else 0, "Health": {"Status": "healthy"}},
        "HostConfig": {"RestartPolicy": {"Name": "unless-stopped" if running else "no"}},
        "Config": {"Labels": {"org.opencontainers.image.revision": sha},
                   "Env": ["NODE_NAME=" + name, "NODE_TYPE=worker", "EXAMPLE=not-for-argv"]},
    }


class JobTests(unittest.TestCase):
    def mock(self, name, **kwargs):
        p = patch.object(jobs, name, **kwargs)
        result = p.start()
        self.addCleanup(p.stop)
        return result

    def setUp(self):
        self.source, self.next = record(OLD), record(NEW)
        self.old = container(OLD, "running")
        self.new = container(NEW, "created")

    def test_previously_approved_worker_pin_has_no_web_dependency(self):
        item = dict(self.next, jobs=self.source["jobs"])
        verify = self.mock("verify", return_value=True)
        create = self.mock("docker")
        self.assertIs(jobs.handoff(self.source, item), True)
        verify.assert_called_once_with(item)
        create.assert_not_called()

    def test_approvals_cover_every_pin_and_detect_conflicting_artifacts(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            directory = root / "approved"
            directory.mkdir(mode=0o700)
            self.mock("ROOT", new=root)
            self.mock("key", return_value="a" * 64)
            approved = {"a" * 64: self.source, "c" * 64: record(READ)}
            self.mock("approved", side_effect=approved.__getitem__)
            (directory / ("a" * 64)).touch()
            with self.assertRaisesRegex(Unsafe, "missing approval"):
                jobs.releases(self.source)
            (directory / ("c" * 64)).touch()
            self.assertEqual(jobs.releases(self.source), {OLD: build(OLD), READ: build(READ)})
            (directory / ("d" * 64)).touch()
            for field in ("image", "version", "digest"):
                with self.subTest(field=field):
                    approved["d" * 64] = dict(self.source, **{field: "different"})
                    with self.assertRaisesRegex(Unsafe, "ambiguous"):
                        jobs.releases(self.source)

    def test_current_and_web_only_releases_verify_pinned_worker_and_reader(self):
        active = container(OLD, "running")
        self.mock("bridge")
        self.mock("identity", return_value=active["Id"])
        self.mock("approved", side_effect=lambda key: inventory[key])
        self.mock("key", side_effect=lambda item: item["id"])
        owner = self.mock("owners", return_value=active)
        healthy = self.mock("healthy")
        pg = self.mock("postgres")
        with tempfile.TemporaryDirectory() as tmp:
            self.mock("ROOT", new=Path(tmp).resolve())
            directory = jobs.ROOT / "approved"
            directory.mkdir(mode=0o700)
            inventory = {}
            for sha, generation in ((OLD, "a"), (OLD, "b"), (NEW, "c")):
                item = dict(build(sha), id=generation * 64, jobs={"worker": OLD, "reader": OLD})
                inventory[item["id"]] = item
                (directory / item["id"]).touch()
                self.assertIs(jobs.verify(item), True)
                owner.assert_called_with(build(OLD))
                healthy.assert_called_with(active, build(OLD))
                pg.assert_called_with(True)

    def test_database_requires_strict_sg_sync_and_correct_lock_owner(self):
        psql = self.mock("run", return_value="t|t|t|1|1")
        jobs.postgres(True)
        with self.assertRaises(Unsafe):
            jobs.postgres(False)
        for reply in ("t|t|f|1|1", "t|f|t|1|1", "t|t|t|2|1", "t|t|t|1|0", "t|t|t|0|0"):
            psql.return_value = reply
            with self.assertRaises(Unsafe):
                jobs.postgres(True)
        jobs.postgres(False)

    def test_ownership_rejects_a_second_reader_even_when_it_can_restart_later(self):
        reader = container(READ, "running")
        reader["Config"]["Env"] = ["NODE_TYPE=slave", "SIXONER_USAGE_WORKER=true"]
        extra = copy.deepcopy(reader)
        extra["Id"] = "d" * 64
        extra["State"].update(Status="exited", Running=False)
        self.mock("docker", side_effect=["jobs", "jobs", json.dumps([reader, self.old, extra])])
        with self.assertRaisesRegex(Unsafe, "reader ownership"):
            jobs.owners(build(READ))

    def test_pending_reviews_and_stale_readiness_fail_closed(self):
        self.mock("profile")
        self.mock("checksum", return_value=build(OLD)["digest"])
        self.old["NetworkSettings"] = {"Networks": {jobs.NETWORK: {"IPAddress": jobs.ADDRESS}}}
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            self.mock("Path", side_effect=lambda *args: root)
            directory = root / "root/run/background"
            directory.mkdir(parents=True)
            ready = directory / "ready"
            ready.write_text(build(OLD)["version"])
            (directory / "review").touch()
            with self.assertRaisesRegex(Unsafe, "heartbeat"):
                jobs.healthy(self.old, build(OLD))
            (directory / "review").unlink()
            os.utime(ready, (1, 1))
            with self.assertRaisesRegex(Unsafe, "heartbeat"):
                jobs.healthy(self.old, build(OLD))

    def bind(self):
        self.mock("exclusive", side_effect=lambda: contextlib.nullcontext(7))
        self.mock("bridge")
        self.mock("releases", return_value={k: build(k) for k in (OLD, NEW, READ)})
        self.mock("approved", return_value=self.source)
        self.mock("key")
        self.mock("identity", return_value=self.old["Id"])
        self.mock("profile", side_effect=lambda d, *args: jobs.env_of(d))
        self.mock("image_check")
        self.mock("healthy")
        self.verify = self.mock("verify", return_value=True)
        self.publish = self.mock("publish")
        self.pg = self.mock("postgres")
        self.mock("inspect", side_effect=lambda ref: next(
            d for d in (self.old, self.new) if ref in (d["Id"], d["Name"][1:])))
        self.mock("owners", side_effect=lambda _: next(
            (d for d in (self.old, self.new) if d["State"]["Running"]), None))

        def engine(op, *args, **kwargs):
            if op == "update":
                current = jobs.inspect(args[-1])
                current["HostConfig"]["RestartPolicy"]["Name"] = args[0].split("=")[1]
            elif op == "stop":
                self.assertEqual(args, ("--timeout=-1", self.old["Id"]))
                self.assertEqual(self.old["HostConfig"]["RestartPolicy"]["Name"], "no")
                self.old["State"].update(Running=False, Pid=0, Status="exited")
            elif op == "start":
                self.assertFalse(self.old["State"]["Running"])
                self.pg.assert_called_with(False)
                self.assertEqual(args, (self.new["Id"],))
                self.new["State"].update(Running=True, Pid=297, Status="running")
            elif op not in ("ps", "create"):
                self.fail(op)
            return ""
        self.engine = self.mock("docker", side_effect=engine)

    def test_stage_keeps_secrets_out_of_cli_and_never_starts_candidate(self):
        self.bind()
        self.assertTrue(jobs.stage(self.next))
        self.assertEqual([entry.args[0] for entry in self.engine.call_args_list], ["ps", "create"])
        args, kwargs = self.engine.call_args
        self.assertIn("--restart=no", args)
        self.assertIn(jobs.ADDRESS, args)
        self.assertIn(jobs.NETWORK, args)
        self.assertNotIn("not-for-argv", str(args))
        self.assertIn(b"EXAMPLE=not-for-argv\n", kwargs["data"])
        self.assertNotIn(b"SIXONER", kwargs["data"])
        self.publish.assert_not_called()

    def test_handoff_orders_stop_lock_release_start_and_marker(self):
        self.bind()
        self.assertIs(jobs.handoff(self.source, self.next), True)
        self.assertEqual([entry.args[0] for entry in self.engine.call_args_list],
                         ["update", "stop", "start", "update"])
        self.pg.assert_has_calls([call(False), call(True), call(True)])
        self.assertEqual(self.new["HostConfig"]["RestartPolicy"]["Name"], "unless-stopped")
        self.publish.assert_called_once_with(self.old["Id"], self.new["Id"], 7)
        self.assertEqual(self.verify.call_args_list, [call(self.source), call(self.next)])

    def test_environment_drift_is_detected_before_stopping_current_worker(self):
        self.bind()
        self.new["Config"]["Env"].append("UNKNOWN=unsafe")
        with self.assertRaisesRegex(Unsafe, "environment"):
            jobs.handoff(self.source, self.next)
        self.engine.assert_not_called()
        self.publish.assert_not_called()

    def test_failed_drain_or_lingering_lock_never_starts_a_second_worker(self):
        self.bind()
        self.old["State"]["ExitCode"] = 1
        with self.assertRaisesRegex(Unsafe, "drain"):
            jobs.handoff(self.source, self.next)
        self.old["State"]["ExitCode"] = 0
        self.pg.side_effect = Unsafe("still owns lock")
        with self.assertRaisesRegex(Unsafe, "still owns"):
            jobs.handoff(self.source, self.next)
        self.assertFalse(any(c.args[0] == "start" for c in self.engine.call_args_list))
        self.publish.assert_not_called()

    def test_recovery_after_lost_start_ack_never_starts_another_worker(self):
        self.bind()
        self.old["State"].update(Running=False, Pid=0, Status="exited")
        self.old["HostConfig"]["RestartPolicy"]["Name"] = "no"
        self.new["State"].update(Running=True, Pid=231, Status="running")
        self.assertTrue(jobs.handoff(self.source, self.next))
        self.assertEqual([c.args[0] for c in self.engine.call_args_list], ["update"])
        self.publish.assert_called_once()


if __name__ == "__main__":
    unittest.main()
