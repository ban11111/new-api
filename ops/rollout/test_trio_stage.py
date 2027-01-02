import hashlib
import io
import socket
import tempfile
import pg_keepalive
import unittest
from pathlib import Path
from unittest.mock import patch

import trio_stage as stage
from traffic import Unsafe, Throttled, Unhealthy
from trio_manifest import AUX, HOSTS, key, target


def generation(port=23030):
    ports = {host: port + offset for offset, host in enumerate(HOSTS)}
    return dict(schema=3, sha="1" * 40, version="v1.0.0-20261226-11111111", digest="2" * 64,
                mandatory=False, jobs=dict(worker="1" * 40, reader="1" * 40), assets={"/static/js/current.js": "3" * 64}, compatible=[],
                image="sha256:" + "4" * 64, ports=ports,
                ips={host: stage.pool(host)[-1] for host in HOSTS},
                containers={host: f"xingzhi-release-{p}" for host, p in ports.items()})


class TrioStageTest(unittest.TestCase):
    def test_service_probe_follows_exact_writer_and_rejects_changed_route(self):
        env = dict(SQL_DSN="postgres://new_api:test@10.79.43.1:5432/new_api?sslmode=disable",
                   FDE_REPORT_DSN="postgres://fde_dashboard:test@10.79.43.1:5432/fde?sslmode=require",
                   REDIS_CONN_STRING="redis://:test@10.79.43.1:6379/0")
        remote = "10.79.44.1|10.79.44.2|t|t|16"
        local = "127.0.0.1|127.0.0.1|t|t|16"
        for writer, end, row, ok in (
            (stage.SG, stage.SG, remote, True), (stage.OLD, stage.OLD, local, True),
            (stage.SG, stage.OLD, remote, False), (stage.SG, stage.SG, local, False),
            (stage.OLD, stage.OLD, remote, False), (stage.SG, stage.SG, remote.replace("|t|", "|f|"), False),
        ):
            replies = ["dev eth0", row, "dev eth0", row, "dev eth0", "PONG"]
            with patch.object(stage, "database_writer", side_effect=[writer, end]), patch.object(stage, "run", side_effect=replies):
                if ok:
                    stage.check_services(stage.OLD, 1, env)
                else:
                    with self.assertRaises(Unsafe):
                        stage.check_services(stage.OLD, 1, env)


    @unittest.skipUnless(hasattr(socket, "TCP_KEEPIDLE"), "Linux TCP options")
    def test_keepalive_targets_only_outbound_postgres(self):
        with socket.socket() as server, socket.socket() as client:
            server.bind(("127.0.0.1", 0))
            server.listen()
            client.connect(server.getsockname())
            with server.accept()[0] as inbound, patch.object(pg_keepalive, "PEERS", {server.getsockname()}):
                self.assertFalse(pg_keepalive.protect(inbound))
                self.assertFalse(inbound.getsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE))
                for _ in range(2):
                    self.assertTrue(pg_keepalive.protect(client))
                self.assertEqual(client.getsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE), 1)
                self.assertEqual(client.getsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPIDLE), 30)
                self.assertEqual(client.getsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPINTVL), 10)
                self.assertEqual(client.getsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPCNT), 3)
                client.sendall(b"ok")
                self.assertEqual(inbound.recv(2), b"ok")

    def test_only_the_same_withdrawn_process_may_report_maintenance_drain(self):
        item = target(generation(), stage.OLD)
        session = "a" * 32
        marker = dict(container="c", pid=123, started="before", port=item["port"],
                      session=session, sha=item["sha"], node=stage.OLD)
        job = dict(Id="c", State=dict(Pid=123, StartedAt="before", Running=True, Status="running"),
                   HostConfig=dict(RestartPolicy=dict(Name="no")))
        with patch.object(stage, "control", return_value=dict(active=item["port"], withdrawn=True)), \
             patch.object(stage, "trusted") as trusted, patch.object(stage, "LocalSocket") as conn, \
             patch.object(stage, "identity", return_value=job), patch.object(stage, "inspect", return_value=job):
            trusted.return_value.read_bytes.return_value = stage.json.dumps(marker)
            for status in (202, 204):
                conn.return_value.getresponse.return_value.status = status
                self.assertIs(stage.maintenance_admission(stage.OLD, item, "paused", session), status == 204)
            job["State"]["StartedAt"] = "after"
            with self.assertRaisesRegex(Unsafe, "process changed"):
                stage.maintenance_admission(stage.OLD, item, "paused", session)
            self.assertEqual(conn.call_count, 2)

    def test_archive_cannot_reintroduce_a_previous_writer(self):
        local = b"TARGET=127.0.0.1:25435\n"
        for host in HOSTS:
            old = b"TARGET=127.0.0.1:15432\n" if host == stage.OLD else b"TARGET=10.79.44.1:15432\n"
            with patch.object(stage.os.path, "lexists", return_value=False):
                stage.verify_pg_target(host, old, old)
                for saved, live in ((local, old), (old, local), (old, old + b"OTHER=x\n")):
                    with self.assertRaises(Unsafe):
                        stage.verify_pg_target(host, saved, live)
            with patch.object(stage.os.path, "lexists", return_value=True), patch.object(stage, "trusted") as cfg:
                cfg.return_value.read_bytes.return_value = stage.json.dumps(dict(
                    node=host, scope="xz", backends={n: stage.MESH[n] + ":15432" for n in stage.HOSTS[:2]}))
                with self.assertRaises(Unsafe):
                    stage.verify_pg_target(host, old, old)

    def test_no_cross_bridge_or_reserved_infrastructure_allocation(self):
        sets = {name: set(stage.pool(name)) for name in HOSTS}
        self.assertEqual(len(set.union(*sets.values())), sum(map(len, sets.values())))
        self.assertEqual(sets[stage.SG], {f"172.31.44.{i}" for i in range(48, 63)})
        self.assertEqual(sets[AUX], {f"172.30.43.{i}" for i in range(20, 255)})
        self.assertFalse(sets[stage.OLD] & {f"172.22.0.{i}" for i in (1, 3, 4, 5, 31)})
        for ip in ("172.22.0.3", "172.22.0.4", "172.22.0.5", "172.31.44.48"):
            item = target(generation(), stage.OLD)
            item["ips"][stage.OLD] = ip
            with self.assertRaises(Unsafe):
                stage.manifest(stage.OLD, item)

    def test_roles_transport_and_endpoint_overrides(self):
        for name in HOSTS:
            address = "172.31.44.33" if name == stage.SG else "10.79.43.1"
            env = dict(SQL_DSN=f"postgres://new_api:test@{address}:5432/new_api?sslmode=disable",
                       FDE_REPORT_DSN=f"postgres://fde_dashboard:test@{address}:5432/fde?sslmode=require",
                       REDIS_CONN_STRING=f"redis://:test@{address}:6379/0")
            self.assertEqual(len(list(stage.endpoints(name, env))), 3)
            for override in (dict(SQL_DSN=env["SQL_DSN"] + "&host=other"),
                             dict(FDE_REPORT_DSN=env["FDE_REPORT_DSN"].replace("require", "disable")),
                             dict(REDIS_CONN_STRING=env["REDIS_CONN_STRING"] + "?addr=example"),
                             dict(SQL_DSN=env["SQL_DSN"].replace("new_api:", "postgres:"))):
                with self.assertRaises(Unsafe):
                    list(stage.endpoints(name, env | override))

    def test_web_requires_both_switches_in_the_actual_mount_before_admission(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        data, mail = root / "data", root / "mail"
        for directory in (data, mail):
            directory.mkdir(mode=0o700)
        self.enterContext(patch.dict(stage.DATA, dict.fromkeys(HOSTS, data)))
        self.enterContext(patch.dict(stage.MAIL, dict.fromkeys(HOSTS, mail)))
        self.enterContext(patch.object(stage, "PROC", root))
        proc = root / "1/root"
        proc.mkdir(parents=True)
        (proc / "data").symlink_to(data)
        (proc / "run").mkdir()
        (proc / "run/starlace-email").symlink_to(mail)
        env = dict(STARLACE_COMMERCE="true", STARLACE_COMMERCE_FLAG="/data/commerce.enabled",
                   EMAIL_AUTH_DIR="/run/starlace-email")
        running = dict(Running=True, Pid=1, StartedAt="2099-01-01T00:00:00Z")
        flags = (data / "commerce.enabled", mail / "inventory-enabled")
        for flag in flags:
            flag.touch(mode=0o600)
            flag.write_text("true\n")
        for host in HOSTS:
            stage.check_switches(host, env, running)
            for flag in flags:
                flag.unlink()
                with self.assertRaisesRegex(Unsafe, flag.name):
                    stage.check_switches(host, env, {"Running": False})
                flag.touch(mode=0o600)
                flag.write_text("false")
                with self.assertRaisesRegex(Unsafe, flag.name):
                    stage.check_switches(host, env, running)
                flag.write_text("true")
        for override in ({"INVENTORY_ENABLED": "false"}, {"STARLACE_COMMERCE_FLAG": ""},
                         {"STARLACE_COMMERCE": "false"}):
            with self.assertRaises(Unsafe):
                stage.check_switches(stage.SG, env | override, running)
        with self.assertRaisesRegex(Unsafe, "startup configuration"):
            stage.check_switches(stage.SG, env, dict(running, StartedAt="2000-01-01T00:00:00Z"))
        (proc / "run/starlace-email").unlink()
        (proc / "run/starlace-email").mkdir()
        (proc / "run/starlace-email/inventory-enabled").write_text("true")
        with self.assertRaisesRegex(Unsafe, "stale bind"):
            stage.check_switches(stage.SG, env, running)

    def test_redis_failover_requires_exact_targets_and_confirmed_leader(self):
        old = b"TARGET=10.79.44.1:26380\n"
        new = b"TARGET=10.79.44.2:26380\n"
        for bad in (b"TARGET=10.79.44.3:26380\n", new + b"OTHER=1\n", new.replace(b"26380", b"26381")):
            with self.assertRaisesRegex(Unsafe, "invalid Redis target"):
                stage.verify_redis_target(AUX, old, bad)
            with self.assertRaisesRegex(Unsafe, "invalid Redis target"):
                stage.verify_redis_target(AUX, bad, new)
        with patch.object(stage, "trusted") as trusted, patch.object(stage, "run") as run, \
                patch.object(stage, "PROC") as proc, \
                patch.object(stage, "REDIS_GUARD_SHA256", hashlib.sha256(new).hexdigest()):
            trusted.return_value.read_bytes.return_value = new
            trusted.return_value.read_text.return_value = "1 10.79.44.2"
            cmd = proc.__truediv__.return_value.__truediv__.return_value
            cmd.read_bytes.return_value = b"proxyd\0--connections-max=1024\x0010.79.44.2:26380\0"
            run.side_effect = ["confirmed 10.79.44.2:26380 1", "", "42"]
            stage.verify_redis_target(AUX, old, new)
            run.side_effect = ["confirmed 10.79.44.1:26380 1"]
            with self.assertRaisesRegex(Unsafe, "leader mismatch"):
                stage.verify_redis_target(AUX, old, new)
            cmd.read_bytes.return_value = cmd.read_bytes.return_value.replace(b"44.2", b"44.1")
            run.side_effect = ["confirmed 10.79.44.2:26380 1", "", "42"]
            with self.assertRaisesRegex(Unsafe, "proxy changed"):
                stage.verify_redis_target(AUX, old, new)

    def test_missing_backup_never_initializes_without_local_permission(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(stage, "STORE", Path(tmp).resolve()), \
                patch.object(stage, "docker") as docker:
            with self.assertRaises(Unsafe):
                stage.archive(AUX, target(generation(), AUX))
            docker.assert_not_called()
            self.assertFalse(list(Path(tmp).iterdir()))

    def test_same_revision_rotations_are_independent_and_read_only_rechecks_detect_drift(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            legacy = base / "releases"
            store = legacy / "trio"
            self.enterContext(patch.object(stage, "STORE", store))
            self.enterContext(patch.object(stage, "LEGACY", legacy))
            self.enterContext(patch.object(stage, "image_check"))
            self.enterContext(patch.object(stage, "identity"))
            current = generation()
            next_web = generation(23033)
            approved = {key(i): i for i in (current, next_web)}
            self.enterContext(patch.object(stage, "approved", side_effect=approved.get))
            self.enterContext(patch.object(stage, "image_reference", return_value={"identity": "no credentials"}))
            entries = self.enterContext(patch.object(stage, "archive_members", side_effect=lambda n, item, d, r:
                                                   {"release.json": stage.encode(item)}))
            items = [target(i, AUX) for i in (current, next_web)]
            digests = [stage.archive(AUX, i, initialize=True) for i in items]
            self.assertNotEqual(*digests)
            self.assertEqual([stage.archive(AUX, i) for i in items], digests)
            self.assertEqual(len(list(store.glob("*.tar"))), 2)
            entries.side_effect = None
            entries.return_value = {"release.json": b"changed"}
            with self.assertRaises(Unsafe):
                stage.archive(AUX, items[0])

    def test_all_web_nodes_require_the_full_billing_directory(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            ledger = base / "ledger-test"
            ledger.mkdir(mode=0o700)
            env = {"TEXT_ROUTE_CATALOG": "/data/ledger-test/routes.json"}
            files = {"purchase.json": b'{"1/model":"price"}',
                     "extra-input.json": b'{"1/model":{"ShortInputLimit":512}}',
                     "procurement.json": b'{"1":{"unit":1}}'}
            self.enterContext(patch.dict(stage.DATA, dict.fromkeys(HOSTS, base)))
            for filename, body in files.items():
                (ledger / filename).write_bytes(body)
            for name in HOSTS:
                self.assertEqual(stage.billing_files(name, env), files)
                for filename, body in files.items():
                    path = ledger / filename
                    path.unlink()
                    with self.subTest(name=name, filename=filename), self.assertRaises(Unsafe):
                        stage.billing_files(name, env)
                    for invalid in (b"{", b"{}", b'{"1":null}', b'["price"]'):
                        path.write_bytes(invalid)
                        with self.assertRaises(Unsafe):
                            stage.billing_files(name, env)
                    path.write_bytes(body)

    def test_only_pinned_contabo_archives_accept_restored_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            self.enterContext(patch.object(stage, "STORE", base / "store"))
            self.enterContext(patch.object(stage, "LEGACY", base / "legacy"))
            self.enterContext(patch.object(stage, "image_check"))
            self.enterContext(patch.object(stage, "identity"))
            self.enterContext(patch.object(stage, "image_reference"))
            release = generation()
            self.enterContext(patch.object(stage, "approved", return_value=release))
            item = target(release, stage.SG)
            files = {"routes.json": b"routes"}
            self.enterContext(patch.object(stage, "archive_members", side_effect=lambda *args: files.copy()))
            digest = stage.archive(stage.SG, item, initialize=True)
            files["purchase.json"] = b"restored"
            with self.assertRaises(Unsafe):
                stage.archive(stage.SG, item)
            with patch.object(stage, "LEGACY_SG_ARCHIVES", {digest}), patch.object(
                stage, "RESTORED_BILLING", {"purchase.json": hashlib.sha256(b"restored").hexdigest()}
            ):
                self.assertEqual(stage.archive(stage.SG, item), digest)
                files["purchase.json"] = b"changed"
                with self.assertRaises(Unsafe):
                    stage.archive(stage.SG, item)

    def test_retirement_requires_inactive_drained_generation_and_admission(self):
        item = target(generation(), AUX)
        running = dict(Config={"Labels": {stage.GENERATION: "candidate"}}, Id="candidate",
                       State={"Running": True, "Pid": 2, "Status": "running"})
        idle = dict(active=22594, withdrawn=False, requests={})
        inspect = self.enterContext(patch.object(stage, "identity", return_value=running))
        control = self.enterContext(patch.object(stage, "control", return_value=idle))
        admission = self.enterContext(patch.object(stage, "LocalSocket")).return_value
        docker = self.enterContext(patch.object(stage, "docker"))
        inspect.return_value = dict(Config={"Labels": {}})
        with self.assertRaises(Unsafe):
            stage.retire(AUX, item)
        inspect.return_value = running
        control.return_value = idle | dict(active=item["port"])
        with self.assertRaises(Unsafe):
            stage.retire(AUX, item)
        control.return_value = idle | dict(requests={str(item["port"]): 1})
        self.assertFalse(stage.retire(AUX, item))
        admission.request.assert_not_called()
        control.return_value = idle
        admission.getresponse.return_value.status = 409
        self.assertFalse(stage.retire(AUX, item))
        docker.assert_not_called()
        admission.getresponse.return_value.status = 204
        control.side_effect = [idle, idle | dict(active=item["port"])]
        with self.assertRaises(Unsafe):
            stage.retire(AUX, item)
        docker.assert_not_called()

    def test_park_keeps_original_web_warm_and_checks_for_late_admissions(self):
        item = target(generation(), AUX)
        original = dict(Config={"Labels": {}}, Id="original", State={"Pid": 2},
                        HostConfig={"RestartPolicy": {"Name": "unless-stopped"}})
        idle = dict(active=23594, withdrawn=False, requests={})
        self.enterContext(patch.object(stage, "identity", return_value=original))
        control = self.enterContext(patch.object(stage, "control", return_value=idle))
        self.enterContext(patch.object(stage, "check"))
        docker = self.enterContext(patch.object(stage, "docker"))
        admission = self.enterContext(patch.object(stage, "LocalSocket"))
        self.assertTrue(stage.park(AUX, item))
        control.side_effect = [idle, idle | dict(requests={str(item["port"]): 1})]
        self.assertFalse(stage.park(AUX, item))
        control.side_effect = [idle | dict(active=item["port"])]
        with self.assertRaises(Unsafe):
            stage.park(AUX, item)
        docker.assert_not_called()
        admission.assert_not_called()

    def test_unchanged_web_needs_two_definite_failures_and_healthy_dependencies(self):
        item = target(generation(), AUX)
        container = dict(Id="original", Config={"Env": []},
                         State=dict(Running=True, Restarting=False, Pid=22, StartedAt="A"))
        self.enterContext(patch.object(stage, "bridge"))
        self.enterContext(patch.object(stage, "image_check"))
        self.enterContext(patch.object(stage, "archive", return_value="known"))
        self.enterContext(patch.object(stage.time, "sleep"))
        service = self.enterContext(patch.object(stage, "check_services"))
        identity = self.enterContext(patch.object(stage, "identity", return_value=container))
        binary = self.enterContext(patch.object(stage, "checksum", return_value=item["digest"]))
        status = self.enterContext(patch.object(stage, "status"))
        failure = Unhealthy("health HTTP 503")
        status.side_effect = [failure, failure]
        self.assertTrue(stage.confirm_failed(AUX, item))
        self.assertEqual(service.call_count, 2)
        status.side_effect = [failure, item["version"]]
        self.assertFalse(stage.confirm_failed(AUX, item))
        for invalid in (Throttled(), Unsafe(), TimeoutError()):
            status.side_effect = [failure, invalid]
            with self.assertRaises(type(invalid)):
                stage.confirm_failed(AUX, item)
        status.side_effect = [Unhealthy("health HTTP 403")]
        with self.assertRaises(Unsafe):
            stage.confirm_failed(AUX, item)
        status.side_effect = [failure, failure]
        identity.side_effect = [container, container, container | dict(Id="changed")]
        with self.assertRaises(Unsafe):
            stage.confirm_failed(AUX, item)
        identity.side_effect = None
        status.reset_mock()
        service.side_effect = Unsafe("database unavailable")
        with self.assertRaises(Unsafe):
            stage.confirm_failed(AUX, item)
        service.side_effect = None
        binary.return_value = "changed"
        with self.assertRaises(Unsafe):
            stage.confirm_failed(AUX, item)
        status.assert_not_called()

    def test_candidate_pool_caps_and_loopback_preserve_existing_web_template(self):
        item = target(generation(), AUX)
        source = dict(Config={"Env": ["NODE_NAME=original", "NODE_TYPE=slave",
                                     "TEXT_BILLING_SHADOW_DIR=/data/ledger-test",
                                     "TEXT_ROUTE_CATALOG=/data/ledger-test/routes.json",
                                     "SQL_MAX_OPEN_CONNS=6", "SQL_MAX_IDLE_CONNS=5"],
                              "Healthcheck": {"Test": ["CMD", "wget"]}}, Mounts=[
                                  dict(Source="/example/empty", Destination="/data/ledger-test/sixoner-read.key",
                                       RW=False)])
        template = stage.recipe(AUX, item, source)["services"]["web"]
        self.assertEqual(template["restart"], "no")
        self.assertEqual(template["ports"], [f"127.0.0.1:{item['port']}:3000"])
        self.assertTrue(template["volumes"][0]["read_only"])
        self.assertEqual(template["environment"]["SQL_MAX_OPEN_CONNS"], "4")
        self.assertEqual(template["environment"]["SQL_MAX_IDLE_CONNS"], "4")
        self.assertIn("SQL_MAX_OPEN_CONNS=6", source["Config"]["Env"])

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            self.enterContext(patch.dict(stage.DATA, {AUX: root}))
            ledger = root / "ledger-test"
            ledger.mkdir(mode=0o700)
            body = b'{"group":{"Models":{}}}'
            digest = hashlib.sha256(body).hexdigest()
            pinned = item | {"routes_sha256": digest}
            path = ledger / f"routes-{digest}.json"
            path.write_bytes(body)
            path.chmod(0o600)
            cfg = stage.recipe(AUX, pinned, source)["services"]["web"]["environment"]
            self.assertEqual(stage.route_catalog(AUX, cfg), path)
            self.assertEqual(template["environment"]["TEXT_ROUTE_CATALOG"], "/data/ledger-test/routes.json")
            source["Config"]["Env"] = [f"{k}={v}" for k, v in cfg.items()]
            with self.assertRaises(Unsafe):
                stage.recipe(AUX, item, source)
            with self.assertRaises(Unsafe):
                stage.recipe(AUX, item | {"routes_sha256": "../bad"}, source)
            self.enterContext(patch.object(stage,"ROOT",root))
            rates = {"purchase.json": b'{"1/test":"p"}', "procurement.json": b'{"1":{"unit":1}}'}
            pin = hashlib.sha256(stage.encode({k: hashlib.sha256(v).hexdigest()
                                               for k, v in rates.items()})).hexdigest()
            prices = root / "billing" / pin
            prices.mkdir(mode=0o700, parents=True)
            for filename, content in rates.items():
                (prices / filename).write_bytes(content)
                (prices / filename).chmod(0o600)
            candidate = pinned | {"billing_sha256": pin}
            mounts = stage.recipe(AUX, candidate, source)["services"]["web"]["volumes"]
            self.assertEqual({m["target"] for m in mounts if m["read_only"]},
                             {"/data/ledger-test/" + f for f in [*rates, "sixoner-read.key"]})
            source["Mounts"].append(dict(Source=str(prices / "purchase.json"),
                                         Destination="/data/ledger-test/purchase.json", RW=False))
            with self.assertRaisesRegex(Unsafe, "missing price pin"):
                stage.recipe(AUX, pinned, source)
            (prices / "purchase.json").write_bytes(b"changed")
            with self.assertRaisesRegex(Unsafe, "price catalog changed"):
                stage.recipe(AUX, candidate, source)
            path.write_bytes(b"changed")
            with self.assertRaises(Unsafe):
                stage.recipe(AUX, pinned, source)

    def test_original_retirement_needs_matching_cold_standby_and_later_live_release(self):
        old, shadow = generation(), generation(23033)
        old["ips"][AUX] = stage.pool(AUX)[-2]
        item, standby = (target(x, AUX) for x in (old, shadow))
        approvals = {key(x): x for x in (old, shadow)}
        self.enterContext(patch.object(stage, "approved", side_effect=approvals.get))
        original = dict(Id="original", Config={"Labels": {}}, State={"Running": True})
        cold = dict(Id="standby", Config={"Labels": {stage.GENERATION: key(shadow)}},
                    NetworkSettings={"Networks": {stage.NETWORK: {
                        "IPAMConfig": {"IPv4Address": shadow["ips"][AUX]}}}},
                    State=dict(Running=False, Status="exited", OOMKilled=False, ExitCode=0),
                    HostConfig={"RestartPolicy": {"Name": "no"}})
        active = dict(Id="current", Config={"Labels": {"org.opencontainers.image.revision": item["sha"]}})
        self.enterContext(patch.object(stage, "source", return_value=active))
        self.enterContext(patch.object(stage, "identity", side_effect=lambda n, i:
                                      original if i["port"] == item["port"] else cold))
        self.enterContext(patch.object(stage, "inspect", return_value=cold))
        archive = self.enterContext(patch.object(stage, "archive"))
        park = self.enterContext(patch.object(stage, "park", return_value=False))
        stop = self.enterContext(patch.object(stage, "stop_drained", return_value=True))
        with self.assertRaises(Unsafe):
            stage.retire_baseline(AUX, item, standby)
        active["Config"]["Labels"]["org.opencontainers.image.revision"] = "5" * 40
        other = dict(shadow, digest="6" * 64)
        approvals[key(other)] = other
        with self.assertRaises(Unsafe):
            stage.retire_baseline(AUX, item, target(other, AUX))
        cold["State"]["Status"] = "created"
        with self.assertRaises(Unsafe):
            stage.retire_baseline(AUX, item, standby)
        cold["State"]["Status"] = "exited"
        archive.side_effect = Unsafe("missing local archive")
        with self.assertRaises(Unsafe):
            stage.retire_baseline(AUX, item, standby)
        archive.side_effect = None
        self.assertFalse(stage.retire_baseline(AUX, item, standby))
        stop.assert_not_called()
        park.return_value = True
        self.assertTrue(stage.retire_baseline(AUX, item, standby))
        stop.assert_called_once_with(AUX, item, original)

    def test_failed_asset_digest_cannot_publish_bytes(self):
        item = target(generation(), AUX)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            self.enterContext(patch.dict(stage.ROUTERS, {AUX: root / "control.sock"}))
            self.enterContext(patch.object(stage, "identity"))
            response = io.BytesIO(b"unexpected response content")
            response.status = 200
            client = self.enterContext(patch.object(stage.http.client, "HTTPConnection"))
            client.return_value.getresponse.return_value = response
            with self.assertRaises(Unsafe):
                stage.publish(AUX, item)
            client.return_value.getresponse.assert_called_once()
            self.assertFalse((root / "static/js/current.js").exists())


if __name__ == "__main__":
    unittest.main()


class CatalogTest(unittest.TestCase):
    def test_roles_and_docker_metadata(self):
        import json
        import trio_catalog as catalog
        public = dict(open=["github"], settings=dict.fromkeys(catalog.SETTINGS, "configured"), ses_hosts=[stage.OLD])
        vault = dict(env=dict.fromkeys(catalog.SECRETS, "fixture"),
                     mail=dict.fromkeys(catalog.MAIL | {"ses.json"}, "mail"),
                     worker=dict.fromkeys(catalog.ALERTS | {"maintenance.json"}, "worker"))
        for k in ("SQL_DSN", "FDE_REPORT_DSN", "REDIS_CONN_STRING"):
            vault["env"][k] = "fixture@10.79.43.1:port"
        for host in HOSTS:
            web = catalog.render(public, vault, host, "web")
            self.assertFalse(web.keys() & vault["worker"].keys())
            self.assertEqual(host == stage.OLD, "ses.json" in web)
            self.assertIn("github.open", web)
            env = json.loads(web["environment.json"])
            self.assertEqual(host == stage.SG, "172.31.44.33" in env["SQL_DSN"])
            env[catalog.PIN] = "a" * 64
            self.assertEqual({catalog.PIN: "a" * 64}, stage.container_env(env))
            with self.assertRaises(Unsafe):
                stage.env_of({"Config": {"Env": [catalog.PIN + "=" + env[catalog.PIN], "SQL_DSN=other"]}})
        public["sixoner"] = dict(
            SIXONER_API_KEY_ID="9", SIXONER_USAGE_FROM="2026-01-01T00:00:00Z", SIXONER_USAGE_MODE="apply"
        )
        vault["reader"] = {catalog.READER_KEY: "uak_fixture"}
        reader = catalog.render(public, vault, stage.OLD, "reader")
        self.assertEqual(set(reader), {catalog.READER_KEY, "environment.json", "catalog.json"})
        self.assertEqual(
            set(json.loads(reader["environment.json"])),
            catalog.READER_SETTINGS | catalog.READER_SECRETS | {"TEXT_ALERT_ENABLED"},
        )
        for host in HOSTS:
            for role in catalog.roles(host, public):
                self.assertEqual(
                    role == "reader", catalog.READER_KEY in catalog.render(public, vault, host, role)
                )
            if host != stage.OLD:
                with self.assertRaises(Unsafe):
                    catalog.render(public, vault, host, "reader")
        self.assertEqual(catalog.roles(AUX), ("web",))
        for name in (stage.OLD, stage.SG):
            self.assertEqual(catalog.roles(name), ("web", "worker"))
            worker = catalog.render(public, vault, name, "worker")
            self.assertTrue(worker.keys() >= vault["worker"].keys())
            self.assertEqual("172.31.44.33" in json.loads(worker["environment.json"])["SQL_DSN"],
                             name == stage.SG)
            self.assertNotIn("console.key", worker)
        with self.assertRaises(Unsafe):
            catalog.render(public, vault, AUX, "worker")

    def test_immutable_credentials(self):
        import trio_catalog as catalog
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory).resolve() / "sealed"
            catalog.persist(path, b"fixture")
            catalog.persist(path, b"fixture")
            with self.assertRaises(Unsafe):
                catalog.persist(path, b"new")

    def test_console_change_keeps_role_and_endpoint_boundaries(self):
        import trio_console as console
        vault = dict(env={"SQL_DSN": "postgres://user:old@host:5432/db"}, worker={}, mail={"github.client": "id\nsecret"})
        console.change({}, vault, "github.client", "next replacement")
        self.assertEqual("next\nreplacement",vault["mail"]["github.client"])
        with self.assertRaises(Unsafe):
            console.change({},vault,"SQL_DSN","postgres://user:other@different:5432/db")
        console.change({},vault,"SQL_DSN","postgres://user:other@host:5432/db")
        with self.assertRaises(ValueError):
            console.change({},vault,"console.key","override")
        with self.assertRaises(Unsafe):
            console.change({},vault,"open",'["github","github"]')
