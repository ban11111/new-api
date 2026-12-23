import json
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from rehearse import Lab, generation
from unittest.mock import Mock, patch
from traffic import Throttled, Unhealthy, Unsafe

from controller import Controller, Journal, capacity


class Node:
    def __init__(self, index):
        self.index = index
        self.active = 21000 + index * 10
        self.withdrawn = False
        self.failure = None
        self.tag = None
        self.changes = []
        self.retired = []

    def publish(self, item):
        self.check(item)

    def warm(self, item):
        self.check(item)

    def check(self, item):
        if self.failure == item["port"] and self.active == self.failure:
            raise Unhealthy("failed health probe")

    def control(self, action="status", **args):
        if action == "probe":
            self.tag = args["tag"]
        elif action == "switch":
            if not self.withdrawn or self.active != args["from"]:
                raise Unsafe("invalid switch")
            self.active = args["to"]
            self.changes.append(self.active)
        elif action == "withdraw":
            self.withdrawn = True
        elif action == "restore":
            self.withdrawn = False
        return {
            "active": self.active,
            "withdrawn": self.withdrawn,
            "probe": [self.tag, self.hits()],
        }

    def hits(self):
        if self.withdrawn:
            return 0
        if self.peer.withdrawn:
            return 5
        return [4, 1][self.index]

    def probe(self, tag):
        return [
            generation(node.active % 10)["version"]
            for node in [self, self.peer]
            for _ in range(node.hits())
        ]

    def retire(self, item):
        self.retired.append(item["port"])
        return True


def ascending(a, b):
    return a < b


class Rollout(unittest.TestCase):
    def setUp(self):
        self.enterContext(patch("traffic.time.sleep"))
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.journal = Journal(tmp.name)
        self.journal.initialize(generation(0))
        self.a, self.b = Node(0), Node(1)
        self.a.peer, self.b.peer = self.b, self.a
        self.fleet = Lab([self.a, self.b])

    def tick(self):
        Controller(self.journal, self.fleet).tick()

    def test_http_429_survives_remote_protocol(self):
        from release import Remote
        from node import respond
        from traffic import status
        import io
        from contextlib import redirect_stdout
        from unittest.mock import Mock

        with patch("traffic.http.client.HTTPConnection") as conn:
            conn.return_value.getresponse.return_value.status = 429
            with self.assertRaises(Throttled):
                status(3333)
            out = io.StringIO()
            with redirect_stdout(out):
                with patch("node.ROOT") as root:
                    root.__truediv__.return_value.exists.return_value = True
                    respond('{"op":"probe","tag":"test"}')
        remote = Remote("vps-1")
        remote.proc = Mock()
        import json
        with patch.object(remote, "reply", return_value=json.loads(out.getvalue())):
            with self.assertRaises(Throttled):
                remote.probe("test")

    def test_throttled_check_does_not_claim_success_or_freeze(self):
        before = self.journal.read()
        with patch.object(self.a, "probe", side_effect=Throttled):
            with self.assertRaises(Throttled):
                self.tick()
        self.assertEqual(self.journal.read(), before)
        self.tick()
        self.assertFalse(self.journal.read()["frozen"])

    def test_throttle_during_withdrawal_restores_and_freezes(self):
        self.journal.enqueue(generation(1), ascending)
        original = self.a.probe
        def probe(tag):
            if self.a.withdrawn:
                raise Throttled()
            return original(tag)
        with patch.object(self.a, "probe", side_effect=probe):
            with self.assertRaises(Throttled):
                self.tick()
        self.assertTrue(self.journal.read()["frozen"])
        self.assertFalse(self.a.withdrawn)
        self.assertEqual(self.a.changes, [])

    def test_latest_survives_capacity_wait_and_restart(self):
        self.fleet.ready = False
        self.journal.enqueue(generation(1), ascending)
        self.tick()
        self.journal.enqueue(generation(2), ascending)
        self.journal.enqueue(generation(2), ascending)
        self.assertEqual(self.a.changes, [])
        self.fleet.ready = True
        self.tick()
        self.assertEqual(self.a.changes, [21002])
        self.assertEqual(self.b.changes, [21012])
        self.assertEqual(self.journal.read()["live"], generation(2))
        self.assertEqual(self.fleet.notifications, ["waiting for capacity"])

    def test_restart_with_first_node_on_locked_version(self):
        state = self.journal.read()
        state["running"] = generation(1)
        self.journal.write(state, "interrupted")
        self.a.active = 21001
        self.a.withdrawn = True
        self.journal.enqueue(generation(2), ascending)
        self.tick()
        self.assertEqual(self.b.changes, [21011])
        self.assertEqual(self.journal.read()["pending"], generation(2))
        self.tick()
        self.tick()
        self.assertEqual(self.b.changes, [21011, 21012])
        self.assertEqual(self.a.retired, [21000, 21001])

    def test_failed_first_node_does_not_touch_second(self):
        self.a.failure = 21001
        self.journal.enqueue(generation(1), ascending)
        self.tick()
        self.tick()
        self.assertEqual(self.a.changes, [21001, 21000])
        self.assertEqual(self.b.changes, [])
        self.assertTrue(self.journal.read()["frozen"])
        self.assertEqual(
            self.fleet.notifications, ["health failure", "rollback verified"]
        )

    def test_no_rollback_to_unhealthy_baseline(self):
        self.a.failure = self.a.active
        with self.assertRaises(Unsafe):
            self.tick()
        self.assertTrue(self.journal.read()["frozen"])
        self.assertEqual(self.a.changes, [])

    def test_snapshot_failure_blocks_mandatory_release(self):
        self.fleet.guard = Mock()
        self.fleet.snapshot = Mock(side_effect=RuntimeError("snapshot failed"))
        release = dict(generation(1), mandatory=True)
        self.journal.enqueue(release, ascending)
        with self.assertRaises(RuntimeError):
            self.tick()
        self.fleet.snapshot.assert_called_once_with(release["sha"])
        self.assertTrue(self.journal.read()["frozen"])
        self.assertEqual(self.a.changes + self.b.changes, [])

    def test_migration_snapshot_rotation(self):
        from migration_snapshot import preflight
        from pathlib import Path

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            unrelated = root / "manual.dump"
            unrelated.write_bytes(b"keep")

            def capture(path):
                path.write_bytes(b"encrypted" * 100)
                return "f" * 64

            for i in [1, 2, 3, 3]:
                preflight(root, str(i) * 40, capture)
            before = sorted(root.glob("*.age"))
            self.assertEqual(len(before), 3)
            with self.assertRaises(ValueError):
                preflight(root, "4" * 40, lambda path: path.write_bytes(b"short"))
            self.assertEqual(sorted(root.glob("*.age")), before)
            preflight(root, "4" * 40, capture)
            self.assertFalse(before[0].exists())
            self.assertEqual(len(list(root.glob("*.age"))), 3)
            self.assertEqual(len(list(root.glob("*.json"))), 4)
            before[-1].write_bytes(b"corrupt")
            with self.assertRaises(ValueError):
                preflight(root, "5" * 40, capture)
            self.assertTrue(before[1].exists())
            self.assertEqual(unrelated.read_bytes(), b"keep")

    def test_mandatory_release_not_superseded(self):
        self.journal.enqueue(dict(generation(1), mandatory=True), ascending)
        with self.assertRaises(Unsafe):
            self.journal.enqueue(generation(2), ascending)

    def test_shared_pool_budget(self):
        node = {
            "sql": 50,
            "redis": 20,
            "cpu_milli": 900,
            "memory_mb": 1500,
            "disk_mb": 4000,
            "ports": 1,
        }
        policy = {
            "reserve": {"sql": 10, "redis": 10},
            "budget": {"sql": 110, "redis": 50},
            "nodes": [node, node],
        }
        self.assertTrue(capacity([node, node], policy))
        self.assertFalse(capacity([node, dict(node, sql=51)], policy))
        self.assertFalse(capacity([node, dict(node, ports=0)], policy))

    def test_authorization_lost_during_withdrawal_restores_source(self):
        def revoked(release, latest=False):
            if self.a.withdrawn:
                raise Unsafe("authorization revoked")

        self.fleet.guard = revoked
        self.journal.enqueue(generation(1), ascending)
        with self.assertRaisesRegex(Unsafe, "authorization revoked"):
            self.tick()
        self.assertFalse(self.a.withdrawn)
        self.assertEqual(self.a.changes, [])
        self.assertTrue(self.journal.read()["frozen"])

    def test_new_tip_after_first_switch_does_not_replace_locked_artifact(self):
        def tip_moves(release, latest=False):
            if latest and self.a.active == 21001:
                raise Unsafe("new tip")

        self.fleet.guard = tip_moves
        self.journal.enqueue(generation(1), ascending)
        self.tick()
        self.assertEqual(self.journal.read()["live"], generation(1))
        self.assertEqual(self.b.changes, [21011])

    def test_unsafe_fallback_freezes_without_retargeting_traffic(self):
        self.journal.enqueue(generation(1), ascending)
        self.tick()
        self.fleet.ready = False
        self.a.failure = 21001
        with self.assertRaisesRegex(Unsafe, "fallback capacity"):
            self.tick()
        self.assertEqual(self.a.changes, [21001])
        self.assertEqual(self.b.changes, [21011])
        self.assertTrue(self.journal.read()["frozen"])
        self.assertIn("manual review required", self.fleet.notifications)

    def test_original_master_cannot_be_enqueued_or_retired(self):
        from unittest.mock import patch

        import node

        base = dict(generation(0), baseline=True, ports=[22000, 22001])
        with self.assertRaisesRegex(Unsafe, "bootstrap"):
            self.journal.enqueue(base, ascending)
        with patch.object(node, "verify_baseline") as verify:
            self.assertFalse(node.retire(dict(base, port=22000)))
            verify.assert_called_once_with(dict(base, port=22000))

    def test_cold_replica_is_preserved_and_never_warmed(self):
        import json
        import node
        import retention

        base = dict(generation(0), baseline=True, ports=[22000, 22001])
        item = dict(base, port=22001)
        labels = {"org.opencontainers.image.revision": base["sha"],
                  "org.opencontainers.image.version": base["version"]}
        state = dict(Running=False, Status="exited", ExitCode=0, OOMKilled=False)
        policy = dict(Name="no")
        info = dict(Id="replica", Image="image", Config=dict(Labels=labels),
                    State=state, HostConfig=dict(RestartPolicy=policy))
        route = dict(active=22232, withdrawn=False, requests={})
        root = self.journal.root
        self.enterContext(patch.object(node, "ROOT", root))
        self.enterContext(patch.object(retention, "ROOT", root))
        self.enterContext(patch.object(node, "control", return_value=route))
        docker = self.enterContext(patch.object(node, "docker"))
        docker.side_effect = lambda op, *args: {"inspect": json.dumps([info]), "image": "image"}[op]

        with self.assertRaisesRegex(Unsafe, "unhealthy"):
            node.retire(item)
        (root / ".cold-baseline").write_text("replica\n")
        self.assertFalse(node.retire(item))
        with self.assertRaisesRegex(Unsafe, "legacy generation changed"):
            node.warm(item)
        for field, key, value in (
            (info, "Id", "replacement"), (info, "Image", "other"),
            (state, "Running", True), (state, "ExitCode", 137),
            (state, "OOMKilled", True), (policy, "Name", "unless-stopped"),
            (route, "active", 22001), (route, "requests", {"22001": 1}),
        ):
            with self.subTest(key=key), patch.dict(field, {key: value}):
                with self.assertRaises(Unsafe):
                    node.retire(item)
                with self.assertRaises(Unsafe):
                    retention.probe_standby(generation(1), base)

    def test_primary_address_does_not_reuse_gateway_or_checkout(self):
        from stage import worker

        for address in ("172.30.43.2", "172.30.43.3", "172.30.43.20/24"):
            with self.assertRaisesRegex(Unsafe, "dedicated address"):
                worker({}, dict(generation(1), primary_ip=address), 0, 6, 6)


class GatewayServiceChecks(unittest.TestCase):
    def test_wrong_source_or_denied_service_cannot_pass(self):
        from gateway_pool import check_services, HOST, POOL

        env = dict(SQL_DSN=f"postgresql://new_api:sample@{HOST}:5432/new_api?sslmode=disable",
                   FDE_REPORT_DSN=f"postgresql://fde_dashboard:sample@{HOST}:5432/fde?sslmode=require",
                   REDIS_CONN_STRING=f"redis://:sample@{HOST}:6379/0")
        ok = Mock(returncode=0, stdout=POOL[0], stderr="")
        pong = Mock(returncode=0, stdout="PONG", stderr="")
        wrong = Mock(returncode=0, stdout=POOL[1], stderr="")
        denied = Mock(returncode=1, stdout="", stderr="sample")
        for results in ([wrong], [ok, denied], [ok, ok, denied]):
            with patch("gateway_pool.subprocess.run", side_effect=results):
                with self.assertRaisesRegex(Unsafe, "preflight failed") as raised:
                    check_services(123, POOL[0], env)
                self.assertNotIn("sample", str(raised.exception))
        with patch("gateway_pool.subprocess.run", side_effect=[ok, ok, pong]) as run:
            check_services(123, POOL[0], env)
            for call in run.call_args_list:
                self.assertNotIn("sample", " ".join(call.args[0]))

    def test_probe_releases_its_own_endpoint_on_failure(self):
        import gateway_pool as pool

        ip = pool.POOL[0]
        with patch.object(pool, "docker", side_effect=["probe-id", "123 " + ip, "probe-id"]) as docker:
            with patch.object(pool, "check_services", side_effect=Unsafe("connection failed")):
                with self.assertRaisesRegex(Unsafe, "connection failed"):
                    pool.probe(ip, "image", {})
            docker.assert_called_with("stop", "--time", "2", "probe-id")


class GatewayAddresses(unittest.TestCase):
    def setUp(self):
        import gateway_pool as pool

        self.pool = pool
        root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.enterContext(patch.object(pool, "STATE", root))
        self.enterContext(patch.object(pool, "ROOT", root))
        (root / "Caddyfile").touch()
        live = dict(generation(1), primary_ip=pool.POOL[-1])
        (root / "journal.json").write_text(json.dumps(
            dict(live=live, frozen=False, running=None, retired=[])))
        self.enterContext(patch.object(pool, "identity", return_value={
            "State": {"Health": {"Status": "healthy"}}, "Config": {"Env": []}, "Image": "active"}))
        self.probe = self.enterContext(patch.object(pool, "probe"))
        self.used = {pool.POOL[-1]}
        self.real_inventory = pool.occupied
        self.enterContext(patch.object(pool, "occupied", return_value=self.used))
        self.service = {"image": "candidate", "environment": {}}

    def test_parallel_reservations_preserve_rollback_and_consume_once(self):
        pool = self.pool
        shas = ["a" * 40, "b" * 40]
        with ThreadPoolExecutor(max_workers=2) as executor:
            ips = list(executor.map(pool.select, shas))
        self.assertEqual(set(ips), set(pool.POOL[:2]))
        self.assertEqual(pool.select(shas[0]), ips[0])
        release = dict(primary_ip=ips[0], sha=shas[0])
        with self.assertRaisesRegex(Unsafe, "reservation"):
            with pool.staging_address(dict(release, sha=shas[1]), self.service):
                self.fail("cross-release reservation accepted")
        self.used.add(ips[0])
        with self.assertRaisesRegex(Unsafe, "occupied"):
            with pool.staging_address(release, self.service):
                self.fail("occupied address accepted")
        self.used.remove(ips[0])
        self.probe.side_effect = Unsafe("denied")
        with self.assertRaisesRegex(Unsafe, "denied"):
            with pool.staging_address(release, self.service):
                self.fail("failed preflight accepted")
        self.probe.side_effect = None
        with pool.staging_address(release, self.service):
            self.probe.assert_called_with(ips[0], "candidate", {})
        with self.assertRaisesRegex(Unsafe, "reservation"):
            with pool.staging_address(release, self.service):
                self.fail("stale reservation accepted")

    def test_new_address_requires_no_individual_grant(self):
        self.used.update(f"172.30.43.{n}" for n in range(20, 30))
        self.assertEqual(self.pool.select("d" * 40), "172.30.43.30")

    def test_exhaustion_expiry_and_read_only_check(self):
        pool = self.pool
        sha = "a" * 40
        self.used.update(pool.POOL[1:])
        ip = pool.select(sha, check_only=True)
        self.assertEqual(ip, pool.select("b" * 40))
        with self.assertRaisesRegex(Unsafe, "no free"):
            pool.select(sha)
        with patch("gateway_pool.time.time", return_value=10**10):
            self.assertEqual(pool.select(sha), ip)

    def test_inventory_covers_stopped_and_live_and_manifest(self):
        pool = self.pool
        network = {"IPAM": {"Config": [{"Subnet": "172.30.43.0/24"}]},
                   "Options": {"com.docker.network.bridge.name": "br-xingzhi"},
                   "Containers": {"a": {"IPv4Address": pool.POOL[0] + "/24"}}}
        endpoints = [{"IPAMConfig": None}, {"IPAMConfig": {"IPv4Address": pool.POOL[1]}}]
        with patch.object(pool, "docker", side_effect=[json.dumps([network]), "a\nb",
                         "\n".join(map(json.dumps, endpoints))]):
            used = self.real_inventory()
        self.assertTrue({pool.POOL[0], pool.POOL[1], pool.POOL[-1]}.issubset(used))


class Retention(unittest.TestCase):
    def setUp(self):
        self.enterContext(patch("traffic.time.sleep"))
        tmp = self.enterContext(tempfile.TemporaryDirectory())
        self.journal = Journal(tmp)
        self.journal.initialize(generation(0))
        a, b = Node(0), Node(1)
        a.peer, b.peer = b, a
        self.fleet = Lab([a, b])
        controller = Controller(self.journal, self.fleet)
        for n in (1, 2):
            self.journal.enqueue(generation(n), ascending)
            controller.tick()
            controller.tick()
        state = self.journal.read()
        state["retired"] = [dict(generation(3), baseline=True, ports=[22000, 22001])]
        self.journal.write(state, "bootstrap retained")
        self.deleted = []
        self.archives = []
        self.fail = None
        for i, node in enumerate(self.fleet.nodes):
            node.call = Mock(side_effect=self.peer(i))

    def peer(self, index):
        def call(op, target=None, **args):
            if op == "backups":
                self.assertEqual([r["sha"] for r in args["obsolete"]], [generation(0)["sha"]])
                if self.fail == ("backup", index):
                    raise Unsafe("missing rollback backup")
                if "plan" in args:
                    self.assertEqual(self.deleted, [0, 1])
                    self.archives.append(index)
                return ["old.tar"]
            if op == "standby":
                self.assertEqual(target["sha"], generation(1)["sha"])
                if self.fail == ("probe", index):
                    raise Unhealthy("rollback unavailable")
                return "same-image"
            self.assertEqual(op, "reclaim")
            self.assertEqual(target["sha"], generation(0)["sha"])
            self.assertEqual(set(args["keep"]), {generation(i)["sha"] for i in (1, 2, 3)})
            if "plan" not in args:
                if self.fail == ("preflight", index):
                    raise Unsafe("still in use")
                return None if index in self.deleted else ["image", "container"]
            if self.fail == ("remove", index):
                raise OSError("lost connection")
            self.deleted.append(index)
        return call

    def test_ineligible_states_leave_both_nodes_untouched(self):
        from retention import maintain

        original = self.journal.read()
        for change in (dict(frozen=True), dict(pending=generation(4)),
                       dict(running=generation(4)), dict(previous=None),
                       dict(retired=original["retired"] + [generation(1)])):
            self.journal.write(dict(original, **change), "busy")
            maintain(self.journal, self.fleet)
        for node in self.fleet.nodes:
            node.call.assert_not_called()

    def test_both_probes_and_plans_required_before_removal(self):
        from retention import maintain

        for self.fail in (("probe", 1), ("preflight", 1), ("backup", 1)):
            with self.assertRaises((Unhealthy, Unsafe)):
                maintain(self.journal, self.fleet)
            self.assertEqual(self.deleted, [])
        self.fail = ("remove", 1)
        with self.assertRaises(OSError):
            maintain(self.journal, self.fleet)
        self.assertEqual(self.deleted, [0])
        self.assertEqual(self.archives, [])
        self.fail = None
        maintain(self.journal, self.fleet)
        self.assertEqual(self.deleted, [0, 1])
        self.assertEqual(self.archives, [0, 1])
        for node in self.fleet.nodes:
            node.call.reset_mock()
        maintain(self.journal, self.fleet)
        for node in self.fleet.nodes:
            node.call.assert_not_called()

    def test_backup_rotation_protects_versions_and_unmanaged_data(self):
        from pathlib import Path
        import release_backup as backups

        root = Path(self.journal.root).resolve()
        store = root / "releases"
        self.enterContext(patch.object(backups, "STORE", store))
        self.enterContext(patch.object(backups, "ROOT", root))
        self.enterContext(patch.object(backups, "control", return_value={
            "active": 21002, "withdrawn": False, "requests": {},
        }))
        files = [root / name for name in ("runtime.env", "db.env", "Caddyfile", "compose.yaml")]
        for file in files:
            file.write_text("config")
        dump = root / "migration.dump"
        dump.write_text("unmanaged")
        old = generation(0)
        keep = [generation(2), generation(1), dict(generation(3), baseline=True)]

        def export_image(cmd, **kwargs):
            Path(cmd[cmd.index("-o") + 1]).write_bytes(b"saved image")

        with patch("release_backup.subprocess.run", side_effect=export_image):
            for release in [old, *keep]:
                backups.snapshot(release, files)
        plan = backups.rotate(keep, [old])
        for release in keep:
            with self.assertRaises(Unsafe):
                backups.rotate(keep, [release])
        path = backups.archive_path(keep[1])
        data = path.read_bytes()
        path.write_bytes(b"corrupt")
        with self.assertRaises(Unsafe):
            backups.rotate(keep, [old], plan)
        self.assertTrue(backups.archive_path(old).exists())
        path.unlink()
        path.symlink_to(dump)
        with self.assertRaises(Unsafe):
            backups.rotate(keep, [old], plan)
        path.unlink()
        path.write_bytes(data)
        path.chmod(0o600)
        backups.rotate(keep, [old], plan)
        self.assertEqual(backups.rotate(keep, [old]), [])
        self.assertEqual(set(store.iterdir()), {backups.archive_path(r) for r in keep})
        self.assertEqual(dump.read_text(), "unmanaged")


class BackgroundWorker(unittest.TestCase):
    def test_only_background_jobs_on_private_owner(self):
        from background import spec
        release = dict(generation(1), primary_ip="172.30.43.27")
        env = dict(SQL_MAX_OPEN_CONNS="25", SQL_MAX_IDLE_CONNS="10", REDIS_POOL_SIZE="10",
                   SIXONER_USAGE_WORKER="true", SIXONER_USAGE_MODE="apply", NODE_TYPE="master")
        gateway = dict(environment=env, networks={"default": {"ipv4_address": "172.30.43.2"}},
                       ports=["127.0.0.1:13333:3000"],
                       volumes=[dict(type="bind", target="/data"),
                                dict(type="bind", target="/run/starlace-email", read_only=True)])
        config = dict(services=dict(gateway=gateway), networks={"default": dict(name="xingzhi_default")})
        job = spec(config, release)["services"]["worker"]
        self.assertNotIn("ports", job)
        self.assertEqual(job["environment"]["NODE_TYPE"], "worker")
        self.assertNotIn("SIXONER_USAGE_MODE", job["environment"])
        self.assertEqual(job["networks"], gateway["networks"])
        self.assertEqual(env["NODE_TYPE"], "master")
        env["BATCH_UPDATE_ENABLED"] = "true"
        with self.assertRaises(Unsafe):
            spec(config, release)

    def test_pre_worker_rollback_cannot_start_master(self):
        import background
        with patch.object(background, "ENABLED") as enabled, patch.object(background, "run") as git, patch.object(background, "prepare") as create:
            enabled.read_text.return_value = generation(1)["sha"]
            git.side_effect = RuntimeError("not a descendant")
            with self.assertRaises(RuntimeError):
                background.reconcile(generation(0))
            create.assert_not_called()


class ReleaseAlerts(unittest.TestCase):
    def test_only_initial_flock_conflict_is_busy(self):
        import sys
        from release import LockBusy, Remote

        for host, status, acquired in [
            ("vps", 200, False), ("vps-1", 200, False),
            ("vps", 255, False), ("vps", 1, False), ("vps-1", 200, True),
        ]:
            remote = Remote(host, server=True)
            script = 'print(\'{"locked":true}\', flush=True);' if acquired else ""
            cmd = [sys.executable, "-c", script + f"raise SystemExit({status})"]
            with patch.object(remote, "command", return_value=cmd):
                with self.assertRaises(Unsafe) as raised:
                    with remote.locked():
                        remote.reply()
                self.assertEqual(isinstance(raised.exception, LockBusy), status == 200 and not acquired)

    def test_lock_alert_counts_ticks_and_never_advances_receipt(self):
        import runpy
        import subprocess
        from release_alert import incident

        main = runpy.run_path(str(Path(__file__).with_name("xingzhi-release")))["main"]
        state = dict(live=dict(version="v1.0.0-20261221-b0d8050f", sha="abc"),
                     frozen=False, events=[[1, "live abc"]])
        with tempfile.TemporaryDirectory() as tmp, patch("os.chdir"), patch("os.umask"), \
                patch("sys.argv", ["xingzhi-release", "tick"]), patch("subprocess.run") as run:
            root = Path(tmp)
            main.__globals__["ROOT"] = root
            (root / "journal.json").write_text(json.dumps(state))
            receipt = root / "last-ok"
            receipt.write_text("100 abc")
            for status, expected in [(46, 50), (47, 47), (48, 48), (47, 50), (46, 46)]:
                run.return_value = subprocess.CompletedProcess([], status, stderr="")
                code = main()
                self.assertEqual(code, expected)
                self.assertEqual(receipt.read_text(), "100 abc")
                message = incident(state, 100, 300, True, True, code)
                if code == 50:
                    self.assertFalse(message)
                    self.assertIn("6 分钟", incident(state, 100, 461, True, True, code))
                    self.assertIn("定时器", incident(state, 100, 300, False, True, code))
                    self.assertIn("冻结", incident(dict(state, frozen=True), 100, 300, True, True, code))
                elif code == 48:
                    self.assertIn("回滚备用实例核验失败", message)
                else:
                    self.assertIn("连续多轮", message)
            run.return_value = subprocess.CompletedProcess([], 0, stderr="")
            self.assertEqual(main(), 0)
            run.return_value = subprocess.CompletedProcess([], 46, stderr="")
            self.assertEqual(main(), 50)

    def test_standby_failure_logs_only_safe_details(self):
        import io
        import subprocess
        from contextlib import redirect_stdout, redirect_stderr
        from node import respond
        from release import Remote, StandbyFailed

        for failure, expected in [
            (Unsafe("standby tag changed"), "standby tag changed"),
            (Unsafe("secret"), "Unsafe"),
            (subprocess.CalledProcessError(2, ["docker", "secret"]), "exit=2"),
            (Unhealthy("secret"), "direct health check failed"),
        ]:
            out, log = io.StringIO(), io.StringIO()
            with patch("node.handle", side_effect=failure), redirect_stdout(out):
                respond('{"op":"standby"}')
            remote = Remote("vps")
            remote.proc = Mock()
            with patch.object(remote, "reply", return_value=json.loads(out.getvalue())), redirect_stderr(log):
                with self.assertRaises(StandbyFailed):
                    remote.call("standby")
            self.assertIn("vps standby", log.getvalue())
            self.assertIn(expected, log.getvalue())
            self.assertNotIn("secret", out.getvalue() + log.getvalue())

    def test_telegram_topic(self):
        from release_alert import notify

        with tempfile.TemporaryDirectory() as tmp, patch("release_alert.http.client.HTTPSConnection") as conn:
            root = Path(tmp)
            (root / "telegram").write_text('["fixture", "-1"]')
            (root / "telegram.topic").write_text('{"chat_id":-456,"message_thread_id":2}')
            response = conn.return_value.getresponse.return_value
            response.status = 200
            response.read.return_value = b'{"ok":true,"result":{"message_id":9,"chat":{"id":-456},"message_thread_id":2}}'
            notify(root, "check")
            self.assertEqual(json.loads(conn.return_value.request.call_args.args[2]),
                             {"chat_id": -456, "message_thread_id": 2, "text": "check"})
            response.read.return_value = b'{"ok":true,"result":{"message_id":10,"chat":{"id":-456}}}'
            with self.assertRaises(RuntimeError):
                notify(root, "check")

    def test_failure_and_recovery(self):
        from unittest.mock import patch
        from release_alert import check

        with tempfile.TemporaryDirectory() as tmp, patch(
            "release_alert.subprocess.check_output", side_effect=["active", "ActiveState=inactive\nResult=success\nExecMainStatus=0"] * 7
        ), patch("release_alert.notify") as send:
            root = Path(tmp)
            record = root / "notice.json"
            state = dict(live=dict(version="v1.0.0-20261221-b0d8050f", sha="abc"), frozen=True,
                         events=[[100, "rolled back abc"]])
            (root / "journal").write_text(json.dumps(state))
            (root / "last-ok").write_text("100 abc")
            send.side_effect = TimeoutError
            with self.assertRaises(TimeoutError):
                check(root, record, 101)
            self.assertFalse(record.exists())
            send.side_effect = None
            check(root, record, 130)
            self.assertIn("已自动回滚", send.call_args.args[1])
            check(root, record, 131)
            self.assertEqual(send.call_count, 2)
            check(root, record, 1930)
            self.assertEqual(send.call_count, 3)
            state.update(frozen=False, events=[[1931, "operator resumed"]])
            (root / "journal").write_text(json.dumps(state))
            (root / "last-ok").write_text("1931 abc")
            check(root, record, 1932)
            self.assertIn("已恢复", send.call_args.args[1])
            check(root, record, 1933)
            self.assertEqual(send.call_count, 4)

    def test_no_false_recovery_during_startup_or_for_stale_receipt(self):
        from unittest.mock import patch
        from release_alert import check

        with tempfile.TemporaryDirectory() as tmp, patch("release_alert.notify") as send:
            root = Path(tmp)
            record = root / "notice.json"
            state = dict(live=dict(version="v1.0.0-20261221-b0d8050f", sha="abc"),
                         frozen=False, events=[[1, "live abc"]])
            (root / "journal").write_text(json.dumps(state))
            for phase, result, receipt, code in [
                ("failed", "exit-code", "90 abc", 42),
                ("failed", "exit-code", "101 abc", 50),
                ("activating", "success", "101 abc", 0),
                ("inactive", "success", "90 abc", 0),
                ("inactive", "success", "101 other", 0),
                ("inactive", "success", "101 abc", 0),
            ]:
                (root / "last-ok").write_text(receipt)
                props = f"ActiveState={phase}\nResult={result}\nExecMainStatus={code}"
                with patch("release_alert.subprocess.check_output", side_effect=["active", props]):
                    check(root, record, 100 if code == 42 else 102)
                if phase == "failed":
                    self.assertIn("vps 发布锁未确认", send.call_args.args[1])
                self.assertEqual(send.call_count, 2 if phase == "inactive" and receipt == "101 abc" else 1)

    def test_drain_alert_survives_releases_and_requires_confirmed_retirement(self):
        from release_alert import check

        base, first, second, third = map(generation, range(4))
        base["baseline"] = True
        state = dict(live=second, retired=[base, first], retirement={first["sha"]: [0]},
                     frozen=False, events=[[1, "baseline " + base["sha"]],
                                           [10, "live " + first["sha"]],
                                           [100, "live " + second["sha"]]])
        with tempfile.TemporaryDirectory() as tmp, patch("release_alert.notify") as send, patch(
            "release_alert.subprocess.check_output",
            side_effect=["active", "ActiveState=inactive\nResult=success\nExecMainStatus=0"] * 12,
        ):
            root = Path(tmp)

            def scan(now):
                (root / "journal").write_text(json.dumps(state))
                (root / "last-ok").write_text(f"{now} {state['live']['sha']}")
                check(root, root / "notice.json", now)

            scan(1899)
            send.assert_not_called()
            send.side_effect = TimeoutError
            with self.assertRaises(TimeoutError):
                scan(1900)
            send.side_effect = None
            scan(1930)
            self.assertEqual(send.call_count, 2)
            message = send.call_args.args[1]
            self.assertIn("30 分钟", message)
            self.assertIn(first["version"], message)
            self.assertIn("vps", message)
            self.assertNotIn("vps-1", message)
            self.assertNotIn(base["version"], message)
            state["events"].append([2000, "live " + third["sha"]])
            state["live"] = third
            state["retired"].append(second)
            scan(3800)
            self.assertIn(second["version"], send.call_args.args[1])
            self.assertNotIn(first["version"], send.call_args.args[1])
            scan(5529)
            self.assertEqual(send.call_count, 3)
            scan(5530)
            self.assertIn("90 分钟", send.call_args.args[1])
            self.assertEqual(send.call_count, 4)
            state["retirement"][first["sha"]] = [0, 1]
            state["events"].append([5531, "retired node 1 " + first["sha"]])
            scan(5532)
            self.assertEqual(send.call_count, 4)
            state["retired"].remove(first)
            state["events"].append([5533, "retired " + first["sha"]])
            send.side_effect = TimeoutError
            with self.assertRaises(TimeoutError):
                scan(5534)
            send.side_effect = None
            scan(5564)
            self.assertIn("已排空", send.call_args.args[1])
            self.assertIn(first["version"], send.call_args.args[1])
            scan(5594)
            self.assertEqual(send.call_count, 6)

    def test_rollback_cancels_drain_without_false_recovery(self):
        from pathlib import Path
        from release_alert import check_drains

        old, failed = generation(1), generation(2)
        events = [[1, "live " + old["sha"]], [10, "live " + failed["sha"]]]
        state = dict(events=events, retired=[old])
        with tempfile.TemporaryDirectory() as tmp, patch("release_alert.notify") as send:
            root = Path(tmp)
            record = root / "drains.json"
            check_drains(root, record, state, 1810, "stamp")
            send.assert_called_once()
            events.append([1820, "rolled back " + failed["sha"]])
            state["retired"] = [failed]
            check_drains(root, record, state, 1821, "stamp")
            send.assert_called_once()
            check_drains(root, record, state, 3620, "stamp")
            self.assertIn(failed["version"], send.call_args.args[1])
            self.assertNotIn("已排空", send.call_args.args[1])
            self.assertEqual(send.call_count, 2)

    def test_check_health_and_capacity(self):
        from release_alert import incident

        state = dict(frozen=False, events=[[1, "waiting for capacity"]])
        self.assertIn("资源不足", incident(state, 100, 101, True, False))
        self.assertIn("HTTP 429", incident(state, 100, 101, True, True, 43))
        self.assertIn("巡检失败", incident(state, 100, 101, True, True))
        self.assertIn("定时器已停止", incident(state, 100, 101, False, False))
        self.assertIn("6 分钟", incident(state, 100, 461, True, False))
        state.update(frozen=True, events=[[1, "frozen Unsafe"]])
        self.assertIn("队列已冻结", incident(state, 100, 461, True, True))


class PeerAlerts(unittest.TestCase):
    def test_probe_distinguishes_service_and_link(self):
        from unittest.mock import patch
        from peer_alert import probe

        with patch("peer_alert.http.client.HTTPConnection") as http, patch(
            "peer_alert.socket.create_connection"
        ) as ssh:
            reply = http.return_value.getresponse.return_value
            reply.status = 200
            reply.read.return_value = b'{"data":{"setup":true}}'
            self.assertEqual(probe("peer", 1234), "ok")
            reply.status = 503
            self.assertEqual(probe("peer", 1234), "gateway")
            ssh.assert_not_called()
            http.return_value.request.side_effect = TimeoutError
            stream = ssh.return_value.__enter__.return_value.makefile.return_value
            stream.__enter__.return_value.readline.return_value = b"SSH-2.0-test"
            self.assertEqual(probe("peer", 1234), "gateway")
            ssh.side_effect = TimeoutError
            self.assertEqual(probe("peer", 1234), "unreachable")

    def test_threshold_escalation_and_recovery(self):
        from pathlib import Path
        from unittest.mock import patch
        from peer_alert import observe

        with tempfile.TemporaryDirectory() as tmp, patch("peer_alert.notify") as send:
            state = Path(tmp) / "state.json"
            for t, status in enumerate(["gateway", "gateway", "ok", "unreachable", "gateway"]):
                observe(state, tmp, "vps", status, t)
            send.assert_not_called()
            send.side_effect = TimeoutError
            with self.assertRaises(TimeoutError):
                observe(state, tmp, "vps", "gateway", 5)
            send.side_effect = None
            observe(state, tmp, "vps", "gateway", 6)
            self.assertIn("主机仍可达 · vps-1", send.call_args.args[1])
            self.assertIn("探测端 vps ·", send.call_args.args[1])
            for t in range(7, 11):
                observe(state, tmp, "vps", "unreachable", t)
            self.assertIn("对端不可达", send.call_args.args[1])
            observe(state, tmp, "vps", "ok", 11)
            self.assertEqual(send.call_count, 3)
            observe(state, tmp, "vps", "ok", 12)
            self.assertIn("已恢复", send.call_args.args[1])
            observe(state, tmp, "vps", "ok", 13)
            self.assertEqual(send.call_count, 4)


class HostAlerts(unittest.TestCase):
    def test_independent_recoveries(self):
        import host_alerts as host
        state, alert = host.evaluate({}, (96, 0, "run", False))
        self.assertIn("持久化异常", alert)
        self.assertIn("内存紧急", alert)
        state, alert = host.evaluate(state, (94, 0, "run", False))
        self.assertEqual(alert, "")
        state, alert = host.evaluate(state, (93, 0, "run", True))
        self.assertIn("写入恢复", alert)
        self.assertNotIn("安全区间", alert)
        state = {}
        for up in (False, False, False, False, True):
            host.advance(state, "host", "now", up)
        self.assertEqual(len(state["queue"]), 1)
        host.advance(state, "host", "now", True)
        self.assertIn("公网探测恢复", state["queue"][-1])
        self.assertEqual(state["status"], "host")
