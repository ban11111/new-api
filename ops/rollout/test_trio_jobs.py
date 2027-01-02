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
        "RestartCount": 0,
        "Name": "/" + name,
        "Id": sha[0] * 64,
        "State": {"Status": status, "Running": running, "ExitCode": 0, "OOMKilled": False,
                  "Pid": 128 if running else 0, "Health": {"Status": "healthy"}},
        "HostConfig": {"RestartPolicy": {"Name": "unless-stopped" if running else "no"}},
        "Config": {"Labels": {"org.opencontainers.image.revision": sha},
                   "Env": ["NODE_NAME=" + name, "NODE_TYPE=worker", "EXAMPLE=not-for-argv"]},
    }


class JobTests(unittest.TestCase):
    def test_worker_waits_for_authorization_and_rechecks_after_lock_probe(self):
        import signal
        import sys
        from unittest.mock import Mock
        import trio_worker as worker

        job = container(NEW, "created")
        job["Name"] = "/xingzhi-ha-worker-" + NEW[:12]
        marker = json.dumps(dict(id=job["Id"], host=jobs.OLD, ip="test", release="test"))
        for outcome in ("shutdown", "demote", "start"):
            handlers = {}
            broker = Mock()
            broker.authorize.side_effect = [False, True, True]
            guard = Mock()
            guard.primary.return_value = True
            def cancel_or_demote(*args):
                if outcome == "shutdown":
                    handlers[signal.SIGTERM]()
                elif outcome == "demote":
                    guard.primary.return_value = False

            def next_iteration(_):
                if broker.authorize.call_count == 1:
                    docker.assert_not_called()
                    lock.assert_not_called()
                    return
                handlers[signal.SIGTERM]()

            modules = dict(pre_promote=broker, worker_guard=guard, legacy_guard=Mock(inspect_host=lambda: []))
            with contextlib.ExitStack() as stack:
                stack.enter_context(patch.dict(sys.modules, modules))
                stack.enter_context(patch("trio_pair.verify_enrollment"))
                stack.enter_context(patch.object(signal, "signal", side_effect=handlers.__setitem__))
                stack.enter_context(patch.object(worker.time, "sleep", side_effect=next_iteration))
                for name, result in dict(pool=["test"], approved=build(NEW), binding=None,
                                         inspect=job, trusted=Mock(read_bytes=lambda: marker)).items():
                    stack.enter_context(patch.object(worker, name, return_value=result))
                stack.enter_context(patch.object(jobs, "profile"))
                lock = stack.enter_context(patch.object(jobs, "guarded_lock", side_effect=cancel_or_demote))
                docker = stack.enter_context(patch.object(worker, "docker"))
                drain = stack.enter_context(patch.object(worker, "drain"))
                worker.supervise()
                lock.assert_called_once_with(jobs.OLD, False)
                if outcome == "start":
                    self.assertEqual(broker.authorize.call_count, 3)
                    docker.assert_called_once_with("start", job["Id"])
                    drain.assert_called_once_with(job["Id"])
                else:
                    docker.assert_not_called()
                    drain.assert_not_called()

    def test_guarded_worker_dsn_is_socket_only(self):
        from trio_worker import local_env
        from urllib.parse import urlsplit, parse_qs
        for host, address in [("vps","10.79.43.1"), ("vps-contabo","172.31.44.33")]:
            env = dict(SQL_DSN=f"postgres://new_api:a%40b@{address}:5432/new_api?sslmode=disable&connect_timeout=4",
                       REDIS_CONN_STRING=f"redis://:key@{address}:6379/0",
                       FDE_REPORT_DSN=f"postgres://fde_dashboard:secret@{address}:5432/fde?sslmode=require")
            local = json.loads(local_env(host, env))
            dsn = urlsplit(local["SQL_DSN"])
            self.assertIsNone(dsn.hostname)
            self.assertEqual(dsn.password, "a%40b")
            self.assertEqual(parse_qs(dsn.query), dict(host=["/run/xz-worker-pg"], port=["15432"],
                                                      sslmode=["disable"], connect_timeout=["4"]))
            self.assertEqual(local["REDIS_CONN_STRING"],env["REDIS_CONN_STRING"])
            self.assertEqual(local["FDE_REPORT_DSN"],env["FDE_REPORT_DSN"])
            with self.assertRaises(Unsafe):
                local_env("vps-1", env)
            with self.assertRaises(Unsafe):
                local_env(host, dict(env, SQL_DSN=env["SQL_DSN"]+"&host=remote"))

    def test_trial_never_prepares_on_aux_or_with_raw_credentials(self):
        import trio_job_probe as probe
        with patch.object(probe, "approved", return_value=dict(catalog_sha256="a" * 64)), \
             patch.object(probe.worker, "prepare") as prepare:
            for node in ("vps", "vps-contabo", "vps-1"):
                with self.assertRaises(Unsafe):
                    probe.trial(node, "a" * 64, dict(SQL_DSN="untrusted"))
            prepare.assert_not_called()

    def test_web_only_trial_requires_unique_matching_mandatory_worker(self):
        import trio_job_probe as probe
        live = dict(record(NEW), jobs=dict(worker=OLD, reader=OLD), mandatory=False,
                    catalog_sha256="c" * 64, billing_sha256="b" * 64, routes_sha256="a" * 64)
        pinned = dict(live, sha=OLD, mandatory=True)
        with patch.object(probe, "trusted") as root, patch.object(probe, "approved") as approved:
            root.return_value.iterdir.return_value = [Path("1" * 64)]
            approved.return_value = pinned
            self.assertEqual(probe.pinned_worker(live), pinned)
            for change in (dict(mandatory=False), dict(sha=READ), dict(billing_sha256="a" * 64)):
                approved.return_value = dict(pinned, **change)
                with self.assertRaises(Unsafe):
                    probe.pinned_worker(live)
            approved.return_value = pinned
            root.return_value.iterdir.return_value = [Path("1" * 64), Path("2" * 64)]
            with self.assertRaises(Unsafe):
                probe.pinned_worker(live)

    def test_no_legacy_handoff_when_guarded(self):
        import trio_console
        with patch.object(jobs.os.path, "lexists", return_value=True), patch.object(jobs, "docker") as docker:
            with self.assertRaises(Unsafe):
                jobs.handoff(record(OLD),record(NEW))
            with self.assertRaises(Unsafe):
                jobs.preflight(record(OLD), record(NEW))
            with self.assertRaises(Unsafe):
                trio_console.queue(None, {}, {}, {})
            with patch.object(jobs, "verify", return_value=True) as verify:
                self.assertTrue(jobs.handoff(record(OLD), record(OLD)))
                verify.assert_called_once_with(record(OLD))
            docker.assert_not_called()

    def mock(self, name, **kwargs):
        p = patch.object(jobs, name, **kwargs)
        result = p.start()
        self.addCleanup(p.stop)
        return result

    def setUp(self):
        self.source, self.next = record(OLD), record(NEW)
        self.old = container(OLD, "running")
        self.new = container(NEW, "created")

    def test_reader_rotation_waits_for_lock_release(self):
        worker = container(READ, "running")
        old = dict(build(OLD), catalog_sha256="a" * 64)
        new = dict(build(NEW), catalog_sha256="b" * 64)
        self.mock("identity", return_value=worker["Id"])
        self.mock("inventory", side_effect=[([worker], [self.old]), ([worker], [])])
        self.mock("healthy")
        self.mock("parked_reader", return_value=self.new)
        self.mock("inspect", side_effect=[self.old, self.new])
        self.mock("stopped")
        self.mock("query", return_value="t|t|t|1|1")
        engine = self.mock("docker")
        with self.assertRaisesRegex(Unsafe, "lock still held"):
            jobs.handoff_reader(old, new)
        self.assertEqual(
            engine.call_args_list,
            [
                call("update", "--restart=no", self.old["Id"]),
                call("stop", "--timeout=-1", self.old["Id"], timeout=600),
            ],
        )
        self.assertTrue(
            jobs.reader_changed(
                dict(self.source, jobs=dict(reader=OLD, worker=OLD)),
                dict(self.source, jobs=dict(reader=OLD, worker=OLD), catalog_sha256="a" * 64),
            )
        )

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
            for release in inventory.values():
                release["billing_sha256"] = "d" * 64
            self.assertTrue(jobs.verify(item))
            healthy.assert_called_with(active, dict(build(OLD), billing_sha256="d" * 64))
            item["billing_sha256"] = "e" * 64
            with self.assertRaisesRegex(Unsafe, "worker price pin"):
                jobs.verify(item)

    def test_worker_requires_private_sources_and_distinct_valid_senders(self):
        base = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.enterContext(patch.dict(jobs.DATA, {jobs.OLD: base}))
        self.enterContext(patch.dict(jobs.MAIL, {jobs.OLD: base}))
        env = dict(STARLACE_COMMERCE="true", STARLACE_COMMERCE_FLAG="/data/commerce.enabled",
                   EMAIL_AUTH_DIR="/run/starlace-email", TEXT_ALERT_ENABLED="true",
                   TEXT_ALERT_FILE="/run/starlace-email/text-alert.json")
        binding = dict(Channel=8, Account="account", Unit="USD", Mode="live")
        origin = "https://example.com"
        database = self.mock("query", return_value=json.dumps([[origin, 8, "account/USD"]]))
        files = {"commerce.enabled": True, "inventory-enabled": True,
                 "inventory-sources.json": {origin: binding},
                 "inventory-alert.json": ["1:private", "-2"],
                 "inventory-alert.json.topic": dict(chat_id=-2, message_thread_id=1),
                 "text-alert.json": ["1:private", "-3"],
                 "text-alert.json.topic": dict(chat_id=-2, message_thread_id=2)}
        for name, value in files.items():
            path = base / name
            path.touch(mode=0o600)
            path.write_text(json.dumps(value))
        state = self.new["State"]
        jobs.check_worker_config(env, state)
        for name in files:
            path = base / name
            path.unlink()
            with self.assertRaisesRegex(Unsafe, name):
                jobs.check_worker_config(env, state)
            path.touch(mode=0o600)
            path.write_text(json.dumps(files[name]))
        for name, invalid in (
            ("inventory-alert.json", '["1:private", "-3"]'),
            ("inventory-alert.json.topic", '{"chat_id":-2,"message_thread_id":2}'),
            ("text-alert.json.topic", '{"chat_id":-2,"message_thread_id":0}'),
            ("inventory-sources.json", "{}"),
            ("inventory-sources.json", json.dumps({origin: dict(binding, Mode="shadow")})),
            ("inventory-alert.json", "1:private"),
        ):
            with self.subTest(name=name):
                (base / name).write_text(invalid)
                with self.assertRaises(Unsafe) as caught:
                    jobs.check_worker_config(env, state)
                self.assertNotIn("private", str(caught.exception))
                (base / name).write_text(json.dumps(files[name]))
        for rows in ([], [[origin, 8, "other/USD"]], [[origin, 9, "account/USD"]],
                     [[origin, 8, "account/USD"], ["https://other.example", 9, "second/USD"]]):
            database.return_value = json.dumps(rows)
            with self.assertRaisesRegex(Unsafe, "live inventory binding"):
                jobs.check_worker_config(env, state)

        config = dict(Commerce=True, Inventory=True, Sources=files["inventory-sources.json"],
                      InventoryTopic=files["inventory-alert.json.topic"], TextTopic=files["text-alert.json.topic"])
        for name in files:
            if name not in ("inventory-alert.json", "text-alert.json"):
                (base / name).unlink()
        database.side_effect = [json.dumps([1, config]), json.dumps([[origin, 8, "account/USD"]])]
        jobs.check_worker_config(env, state, managed=True)
        database.side_effect = [json.dumps([1, config])]
        (base / "inventory-alert.json").unlink()
        with self.assertRaisesRegex(Unsafe, "inventory-alert.json"):
            jobs.check_worker_config(env, state, managed=True)

    def test_database_requires_strict_sg_sync_and_correct_lock_owner(self):
        psql = self.mock("run", return_value="t|t|t|1|1")
        jobs.postgres(True)
        jobs.guarded_lock(jobs.OLD, True, slot=2)
        self.assertIn(b"objid=2;", psql.call_args.kwargs["data"])
        jobs.guarded_lock("vps-contabo", True, slot=2)
        self.assertIn(b"a.client_addr='10.79.44.1'", psql.call_args.kwargs["data"])
        self.assertNotIn(b"127.0.0.1", psql.call_args.kwargs["data"])
        with self.assertRaises(Unsafe):
            jobs.guarded_lock("vps-1", True, slot=2)
        for node in jobs.deployment.MAIN:
            jobs.guarded_lock(node, True)
            with self.assertRaises(Unsafe):
                jobs.guarded_lock(node, False)
        with self.assertRaises(Unsafe):
            jobs.guarded_lock("vps-1", True)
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
        jobs.releases.return_value[NEW]["billing_sha256"] = "d" * 64
        self.mock("price_mounts", return_value={"/data/ledger/purchase.json": Path("/approved/purchase.json")})
        self.assertTrue(jobs.stage(self.next))
        self.assertEqual([entry.args[0] for entry in self.engine.call_args_list], ["ps", "create"])
        args, kwargs = self.engine.call_args
        self.assertIn("--restart=no", args)
        self.assertIn(jobs.ADDRESS, args)
        self.assertIn(jobs.NETWORK, args)
        self.assertIn("type=bind,src=/approved/purchase.json,dst=/data/ledger/purchase.json,readonly", args)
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

    def test_incomplete_candidate_cannot_take_over_from_healthy_worker(self):
        profile = jobs.profile
        self.bind()
        self.new["Image"] = build(NEW)["image"]
        cfg = self.new["Config"]
        cfg["Labels"]["org.opencontainers.image.version"] = build(NEW)["version"]
        cfg.update(Entrypoint=["/new-api"], Healthcheck={"Test": ["CMD-SHELL", "test -s /run/background/ready"]})
        cfg["Env"].extend(["BATCH_UPDATE_ENABLED=false", "ENABLE_PPROF=false", "FDE_STRIPE_RECONCILE_LIVE=true",
                           "STARLACE_COMMERCE=true", "STARLACE_COMMERCE_FLAG=/data/commerce.enabled",
                           "EMAIL_AUTH_DIR=/run/starlace-email"])
        self.new["HostConfig"].update(PortBindings={}, PublishAllPorts=False, NetworkMode=jobs.NETWORK,
                                      Privileged=False, CapDrop=["ALL"], SecurityOpt=["no-new-privileges:true"],
                                      Tmpfs={"/run/background": "mode=0700,size=1m"})
        self.new["NetworkSettings"] = {"Networks": {jobs.NETWORK: {"IPAMConfig": {"IPv4Address": jobs.ADDRESS}}}}
        self.new["Mounts"] = [dict(Type="bind", Source=str(jobs.DATA[jobs.OLD]), Destination="/data", RW=True),
                              dict(Type="bind", Source=str(jobs.MAIL[jobs.OLD]), Destination="/run/starlace-email", RW=False)]
        self.mock("endpoints", return_value=[])
        self.mock("check_switches")
        cfg["Env"].extend(["TEXT_ALERT_ENABLED=true", "TEXT_ALERT_FILE=/run/starlace-email/text-alert.json"])
        self.mock("mounted_config", side_effect=Unsafe("missing inventory-alert.json"))
        jobs.profile.side_effect = lambda d, *args: jobs.env_of(d) if d is self.old else profile(d, *args)
        for operation in (jobs.preflight, jobs.handoff):
            with self.assertRaisesRegex(Unsafe, "missing inventory-alert.json"):
                operation(self.source, self.next)
        self.engine.assert_not_called()
        self.publish.assert_not_called()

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



class WorkerPairTest(unittest.TestCase):
    def setUp(self):
        import trio_pair as pair
        self.pair = pair
        self.members = {name: dict(host=name, release="9" * 64, id=str(i) * 64, ip=pair.stage.pool(name)[0])
                        for i, name in enumerate(pair.MAIN)}
        self.receipt = dict(session="a" * 32, live="b" * 64, members=self.members)

    def test_stale_partial_and_mismatched_pair_rejected(self):
        args = ("vps", self.members["vps"], "a" * 32, "b" * 64)
        self.pair.validate(self.receipt, *args)
        for field, value in (("id", self.members["vps"]["id"]), ("release", "3" * 64),
                             ("ip", self.members["vps"]["ip"]), ("host", "vps-1")):
            bad = copy.deepcopy(self.receipt)
            bad["members"]["vps-contabo"][field] = value
            with self.assertRaises(Unsafe):
                self.pair.validate(bad, *args)
        for bad in (dict(self.receipt, session="e" * 32), dict(self.receipt, live="d" * 64),
                    dict(self.receipt, members={"vps": args[1]})):
            with self.assertRaises(Unsafe):
                self.pair.validate(bad, *args)

    def test_standby_rejects_failed_worker_before_promotion(self):
        node = "vps"
        cfg = self.members[node]
        job = container(OLD, "exited")
        job["Id"] = cfg["id"]
        args = (node, self.receipt["session"], self.receipt["live"])
        with (patch.object(self.pair, "recorded", return_value=(self.receipt, cfg, build(OLD))),
              patch.object(self.pair, "trusted") as marker,
              patch.object(self.pair.stage, "run"),
              patch.object(jobs, "inventory", return_value=([], [])) as inventory,
              patch.object(self.pair.worker, "inspect", return_value=job),
              patch.object(self.pair.worker, "docker") as docker,
              patch.object(jobs, "profile") as profile, patch.object(self.pair, "event") as event):
            marker.return_value.read_bytes.return_value = json.dumps(cfg).encode()
            for bad in ({"ExitCode": 1}, {"OOMKilled": True}, {"Pid": 77}, {"Error": "mount failed"}):
                with patch.dict(job["State"], bad), self.assertRaises(Unsafe):
                    self.pair.standby(*args)
            with patch.dict(job, RestartCount=1), self.assertRaises(Unsafe):
                self.pair.standby(*args)
            event.assert_not_called()
            profile.assert_not_called()
            for status in ("created", "exited"):
                with patch.dict(job["State"], Status=status):
                    self.pair.standby(*args)
                    event.assert_called_once_with(parked=True)
                    event.reset_mock()
            inventory.side_effect = [([], []), ([job], [])]
            with self.assertRaises(Unsafe):
                self.pair.standby(*args)
            event.assert_not_called()
            docker.assert_not_called()

    def test_no_removal_of_used_or_enrolled_candidate(self):
        node = "vps"
        cfg = self.members[node]
        d = container(OLD, "running")
        d["Id"] = cfg["id"]
        with (patch.object(self.pair, "recorded", return_value=(self.receipt, cfg, build(OLD))),
              patch.object(self.pair.stage, "inspect", return_value=d),
              patch.object(self.pair.stage, "docker", return_value=d["Id"]) as docker):
            for enrolled in (True, False):
                with patch("os.path.lexists", return_value=enrolled), self.assertRaises(Unsafe):
                    self.pair.cancel(node, self.receipt["session"], self.receipt["live"])
            self.assertEqual([c.args[0] for c in docker.call_args_list], ["ps"])


class PairedReleaseTests(unittest.TestCase):
    def setUp(self):
        from test_trio_release import artifact
        from trio_manifest import key
        self.source = dict(artifact(1), mandatory=True, catalog_sha256="4"*64,
                           routes_sha256="5"*64, billing_sha256="6"*64)
        self.dest = dict(artifact(2), mandatory=True, catalog_sha256="7"*64,
                         routes_sha256="5"*64, billing_sha256="8"*64, config_parent=key(self.source))

    def test_only_approved_adjacent_pairs_can_rotate_in_either_direction(self):
        import trio_handoff as rotate
        a, b = self.source, self.dest
        rotate.compatible(a, b)
        rotate.compatible(b, a)
        self.assertNotEqual(jobs.controlled_name(a), jobs.controlled_name(b))
        for change in (dict(mandatory=False), dict(config_parent="9"*64),
                       dict(jobs=dict(worker=b["sha"], reader=READ))):
            with self.assertRaises(Unsafe):
                rotate.compatible(a, dict(b, **change))

    def test_enrollment_survives_lost_reply_and_verifies_both_files(self):
        from unittest.mock import Mock
        from trio_manifest import MAIN, key
        import trio_handoff as h
        import trio_pair as pair
        import trio_worker as worker
        a, b = self.source, self.dest
        releases = {key(x): x for x in (a,b)}
        session = "a"*32
        def receipt(item, i):
            return dict(session=session, live=key(item), members={
                n:dict(host=n, ip=h.stage.pool(n)[i], id=str(i+j)*64, release=key(item))
                for j,n in enumerate(MAIN)})
        old, new = receipt(a,1), receipt(b,3)
        n = MAIN[1]
        agent = Mock()
        agent.name = n
        agent.checked = {b["ports"][n]:key(b)}
        agent.route.return_value = dict(active=b["ports"][n], withdrawn=False)
        req = dict(source=key(a), dest=key(b), writer=MAIN[0], phase="enroll", session=session, pair=new)
        with tempfile.TemporaryDirectory() as tmp, contextlib.ExitStack() as stack:
            root = Path(tmp).resolve()
            for obj, name, value in [(h,"ROOT",root),(pair,"RECEIPT",root/"receipt"),
                    (worker,"MARKER",root/"marker"),(pair,"approved",releases.__getitem__),
                    (h,"approved",releases.__getitem__),(h.stage,"database_writer",lambda _:MAIN[0]),
                    (jobs,"inventory",lambda:([],[])),(h.stage,"run",lambda *_:"inactive"),
                    (worker,"verify_parked",Mock())]:
                stack.enter_context(patch.object(obj,name,value))
            for path, data in [(root/"pairs"/key(x),r) for x,r in ((a,old),(b,new))]+[
                    (pair.RECEIPT,old),(worker.MARKER,old["members"][n]),
                    (root/"candidates"/key(b),new["members"][n])]:
                h.catalog.persist(path,h.catalog.encode(data))
            for _ in range(2):
                self.assertTrue(h.operate(agent,req))
                pair.verify_enrollment(new["members"][n])
            with self.assertRaises(Unsafe):
                pair.verify_enrollment(old["members"][n])

    def test_writer_changes_and_missing_approvals_fail_closed(self):
        import trio_console as console
        from trio_manifest import MAIN
        request = dict(action="receipt", id="k"*30, before="pending", status="preparing", answer="", target="")
        with patch.object(jobs, "query", return_value="") as query, patch("trio_stage.database_writer",
                                                                           return_value=MAIN[0]):
            with self.assertRaises(Unsafe):
                console.writer_command(MAIN[1], request)
            with self.assertRaises(Unsafe):
                console.writer_command(MAIN[0], dict(request, status="applied"))
            query.assert_not_called()
            with self.assertRaises(Unsafe):
                console.writer_command(MAIN[0], request)
            query.assert_called_once()

    def test_lost_lock_acknowledgment_blocks_start_and_recovery_rechecks(self):
        from unittest.mock import Mock
        from trio_manifest import HOSTS, MAIN, key
        import trio_handoff as rotate
        a, b = self.source, self.dest
        for writer in MAIN:
            peer, = set(MAIN) - {writer}
            ctl = Mock()
            run = dict(rotation=dict(source=key(a), dest=key(b), writer=writer, session="c"*32), completed=[])
            ctl.state = dict(running=run, ha_checkpoint=dict(session="c"*32))
            nodes = {n: Mock() for n in HOSTS}
            nodes[peer].call.return_value = True
            nodes[writer].call.side_effect = [True, False]
            with patch.object(jobs, "releases", return_value={a["sha"]:a}), patch("trio_stage.inspect",
                    return_value={"Id":"test"}), patch("trio_stage.database_writer", return_value=writer) as leader:
                with self.assertRaises(Unsafe):
                    rotate.finish(ctl, nodes, a, b)
                self.assertEqual(run["completed"], [peer+" stop",writer+" stop"])
                leader.return_value = peer
                with self.assertRaises(Unsafe):
                    rotate.finish(ctl, nodes, a, b)
                self.assertEqual(nodes[writer].call.call_count, 2)
                ctl.verify_jobs.assert_not_called()

    def test_forward_and_reverse_handoff_preserve_one_owner(self):
        from unittest.mock import Mock
        from trio_manifest import HOSTS, MAIN, key
        import trio_handoff as rotate
        for writer in MAIN:
            for a, b in ((self.source, self.dest), (self.dest, self.source)):
                run = dict(rotation=dict(source=key(a), dest=key(b), writer=writer, session="c"*32), completed=[])
                ctl = Mock(state=dict(running=run, ha_checkpoint=dict(session="c"*32)))
                events = []
                nodes = {name: Mock() for name in HOSTS}
                for name in MAIN:
                    nodes[name].call.side_effect = lambda op, n=name, **kw: events.append((n, kw["phase"])) is None
                def inspect(name):
                    return dict(Id=name, State=dict(Running=name=="old"))
                def builds(item):
                    return {a["sha"]:dict(item, slot="old" if item == a else "new")}
                with contextlib.ExitStack() as stack:
                    for name, fn in (("releases", builds), ("reader_name", lambda build: build["slot"]),
                                     ("inventory",lambda: ([],[])), ("reader_redis",lambda *_:"1"),
                                     ("parked_reader",Mock()), ("healthy",Mock())):
                        stack.enter_context(patch.object(jobs, name, fn))
                    stack.enter_context(patch("trio_stage.inspect", inspect))
                    stack.enter_context(patch("trio_stage.database_writer", return_value=writer))
                    docker = stack.enter_context(patch("trio_stage.docker"))
                    stack.enter_context(patch.object(rotate, "ready"))
                    rotate.finish(ctl, nodes, a, b)
                    rotate.finish(ctl, nodes, a, b)
                    self.assertEqual(events, [(next(n for n in MAIN if n != writer), "stop"), (writer,"stop"),
                                              (writer,"released"), (next(n for n in MAIN if n != writer),"enroll"),
                                              (writer,"enroll"), (writer,"start"),
                                              (next(n for n in MAIN if n != writer),"start"),
                                              (writer,"reader_free"), (writer,"reader_held")])
                    self.assertEqual(docker.call_args_list, [call("update","--restart=no","old"),
                        call("stop","--timeout=-1","old",timeout=600), call("start","new",timeout=90),
                        call("update","--restart=unless-stopped","new")])
                    ctl.verify_jobs.assert_called_with(nodes, b)


if __name__ == "__main__":
    unittest.main()
