import copy
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import time
import unittest
from unittest.mock import patch

import backup_channel as client
import trio_backup as server
from traffic import Unsafe


class BackupTests(unittest.TestCase):
    def setUp(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        key = root / "test"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-f", str(key), "-N", ""], check=True)
        allowed = root / "allowed"
        allowed.write_text("backup-channel " + key.with_suffix(".pub").read_text())
        allowed.chmod(0o600)
        self.enterContext(patch.object(client, "KEY", key))
        self.enterContext(patch.object(server, "SIGNERS", allowed))
        self.enterContext(patch.object(server, "EVENTS", root / "events"))
        self.plan = dict(Channel=7, Name="backup", Pool="pool", Origin="https://example.invalid",
                         Group="g", External="2", Unit=1, Base="b"*64, Fingerprint="a"*64, Nonce="a"*32,
                         Models={"m": dict(Template=1, Target=3, Price="p+c", Paths=["gemini"])})
        self.request = dict(action="apply", nonce=self.plan["Nonce"], time=int(time.time()), plan=self.plan)

    def test_scope_and_replay(self):
        envelope = client.signed(self.request)
        self.assertEqual(server.verify(envelope), self.request)
        raw = server.encode(self.plan)
        identifier = hashlib.sha256(raw).hexdigest()
        server.record(identifier, envelope)
        with self.assertRaises(FileExistsError):
            server.record(identifier, envelope)
        row = dict(id=identifier, field="backup.7", base=self.plan["Base"], actor=1)
        self.assertEqual(server.authorize_command(row, raw), self.plan)
        with self.assertRaises(Unsafe):
            server.authorize_command(dict(row, field="backup.8"), raw)
        with self.assertRaises(Unsafe):
            server.verify(client.signed(dict(self.request, time=1)))
        envelope["request"]["action"] = "finish"
        with self.assertRaises(subprocess.CalledProcessError):
            server.verify(envelope)

    def test_append_only(self):
        old = dict(Channel=1, Path="gemini", TextOnly=True)
        routes = dict(pool=dict(Models=dict(m=[old])))
        public = dict(files={"routes.json": json.dumps(routes), "purchase.json": "{}", "procurement.json": "{}"})
        for field, value in (("Channel", 1), ("Pool", "unknown"), ("settings", {})):
            with self.assertRaises((Unsafe, KeyError)):
                server.append_backup(copy.deepcopy(public), dict(self.plan, **{field: value}))
        server.append_backup(public, self.plan)
        files = public["files"]
        self.assertEqual(json.loads(files["routes.json"])["pool"]["Models"]["m"], [old, dict(old, Channel=7)])
        self.assertEqual(json.loads(files["purchase.json"]), {"7/m": "p+c"})
        self.assertEqual(json.loads(files["procurement.json"])["7"]["group_id"], "2")
        with self.assertRaises(Unsafe):
            server.append_backup(public, self.plan)
