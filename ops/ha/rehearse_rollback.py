"""Offline rehearsal: adopt a pre-existing database, abort before opening writes."""
from contextlib import suppress
import json
import subprocess
import sys

import rehearse as lab
from cutover_quorum import Quorum, Instance
sys.path.insert(0, str(lab.HERE.parent / "rollout"))
import trio_jobs
import trio_snapshot
from expand_claims import EXPAND
from rehearse import NAMES, NODES, SCOPE, database, docker, run, sql, wait, writer

PG = "/labdata/pg"
OLD_CONFIG = ("postgresql.conf", "postgresql.auto.conf", "pg_hba.conf", "pg_ident.conf")


def control(node, action):
    if action == "start":
        run(node, "mkdir", "-p", "/labdata/external")
        for filename in ("postgresql.conf", "pg_hba.conf", "pg_ident.conf"):
            run(node, "cp", "-n", PG + "/" + filename, "/labdata/external/")
    run(node, "pg_ctl", "-D", PG, "-l", "/labdata/legacy.log", "-w", "-m", "fast",
        "-o", "-c config_file=/labdata/external/postgresql.conf -c hba_file=/labdata/external/pg_hba.conf"
        " -c ident_file=/labdata/external/pg_ident.conf", action, timeout=40)


def identity(node):
    return sql(node, "SELECT system_identifier, timeline_id FROM pg_control_system(), pg_control_checkpoint()")


def seal(node):
    return run(node, "sha256sum", *[PG + "/" + name for name in OLD_CONFIG],
               *["/labdata/external/" + name for name in OLD_CONFIG if name != "postgresql.auto.conf"])


def rehearsal():
    lab.create()
    cluster = str(json.loads(run("next", "env", "ETCDCTL_API=3", "etcdctl", "endpoint", "status",
                                 "-w", "json"))[0]["Status"]["header"]["cluster_id"])
    run("old", "initdb", "-D", PG, "-A", "trust", "--no-sync", timeout=30)
    run("old", "sh", "-c", """echo "listen_addresses='*'
wal_log_hints=on
wal_keep_size=128MB
synchronous_commit=remote_apply" >> /labdata/pg/postgresql.conf
echo 'host replication replicator all trust' >> /labdata/pg/pg_hba.conf
echo 'host all all all trust' >> /labdata/pg/pg_hba.conf""")
    control("old", "start")
    sql("old", "CREATE ROLE replicator REPLICATION LOGIN; CREATE TABLE marker (v text); "
               f"INSERT INTO marker VALUES ('{SCOPE}')")
    original = identity("old")
    for peer in NAMES[1:]:
        run(peer, "pg_basebackup", "-D", PG, "-d", f"host=old user=replicator application_name={peer}",
            "-R", "-X", "stream", "--no-sync", "-c", "fast", timeout=60)
        control(peer, "start")
    run("old", "sh", "-c", """echo "synchronous_standby_names='FIRST 1 (next,aux)'"  >> /labdata/external/postgresql.conf""")
    sql("old", "SELECT pg_reload_conf()")
    wait("legacy synchronous cluster", lambda: lab.sync("old", "next") and
         all(sql(n, "SELECT v FROM marker") == SCOPE for n in NAMES))
    run("old", "sh", "-c", """cd /labdata
export NODE_TYPE=worker NODE_NAME=lab-schema GIN_MODE=release REDIS_CONN_STRING=redis://aux:6379
export SQL_DSN='postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable'
/previous >schema.log 2>&1
grep -q 'invalid runtime configuration' schema.log""", timeout=45)
    lab.seed_runtime()
    sql("old", "CREATE ROLE new_api LOGIN; GRANT CREATE ON SCHEMA public TO new_api")
    sql("old", EXPAND)
    sql("old", "INSERT INTO billing_request_claims VALUES ('prior','pre-release',1)")
    sql("old", EXPAND)
    print("PASS idempotent expansion before the Web rollout")
    lab.docker_handoff("old", legacy=True)
    sql("old", "CHECKPOINT")
    watermark = sql("old", "SELECT pg_current_wal_flush_lsn()")
    wait("rollback watermark", lambda: all(
        sql(n, f"SELECT pg_last_wal_replay_lsn()>='{watermark}'") == 't' for n in NAMES[1:]))
    hashes = {}
    for node in reversed(NAMES):

        hashes[node] = seal(node)
        run(node, "mkdir", "/labdata/legacy")
        run(node, "cp", *[PG + "/" + name for name in OLD_CONFIG], "/labdata/legacy/")
        run(node, "cp", "-r", "/labdata/external", "/labdata/legacy/")
    for node in reversed(NAMES):
        control(node, "stop")
        run(node, "test", "!", "-e", PG + "/postmaster.pid")
    print("PASS legacy postmasters stopped before single-use startup")
    for node in NAMES:
        run(node, "python3", "-IB", "-c", """
import sys
sys.path.insert(0, "/lab")
from initial_start import *
AUTH.parent.mkdir(mode=0o755, exist_ok=True)
os.umask(0o077)
state=identity(Path("/labdata/pg"), Path("/usr/lib/postgresql/16/bin/postgres"),
               Path("/labdata/external/postgresql.conf"))
assert state["standby"] == (sys.argv[1] != "old")
with AUTH.open("x") as f:
    json.dump(dict(identity=state, owner="postgres", lib="", issued=time.monotonic()), f)
""", node, user="root")
        run(node, "sh", "-c", "exec python3 -IB -c 'import sys;sys.path.insert(0, \"/lab\");from initial_start import start;start()' >>/labdata/initial.log 2>&1",
            user="root", background=True)
        wait("one-shot " + node, lambda: identity(node) == original)
        run(node, "test", "!", "-e", "/run/xz-fencing/initial-once")
    wait("standbys follow the original writer", lambda: lab.sync("old", "next") and
         all(sql(n, "SELECT pg_is_in_recovery()") == "t" for n in NAMES[1:]))
    def command(*args, data=None):
        return json.loads(run("old", "env", "ETCDCTL_API=3", "etcdctl", "-w", "json", *args, data=data))

    members = {"old": Instance(lab.PROVIDER, 11, "old", "192.0.2.11"),
               "next": Instance("contabo" if lab.PROVIDER == "orange" else "orange", 22, "next", "192.0.2.22"),
               "aux": Instance("orange", 33, "aux", "192.0.2.33")}
    quorum = Quorum(command, cluster, SCOPE, original.split("|")[0], members, "a" * 32, NAMES)
    quorum.initialize()
    print("PASS protected maintenance and paused configuration")
    started = {n: sql(n, "SELECT pg_postmaster_start_time()") for n in NAMES}
    for node in NAMES:
        # The live postmaster keeps its command-line config_file. Only a
        # root-installed include delegates PostgreSQL policy to Patroni.
        run(node, "mkdir", "-m", "700", "/labdata/managed")
        run(node, "cp", "/labdata/external/postgresql.conf", "/labdata/managed/postgresql.conf")
        run(node, "sh", "-ec", """cd /labdata/external
echo "include='/labdata/managed/postgresql.conf'" >postgresql.conf
chown -R root:postgres .
chmod 640 *.conf
chmod 750 .""", user="root")
        run(node, "test", "!", "-w", "/labdata/external")
        assert sql(node, "SELECT pg_reload_conf()") == "t"
        for path, value in (("scope", SCOPE), ("system", original.split("|")[0]), ("cluster", cluster)):
            run(node, "sh", "-c", "cat >/run/lab-" + path, data=value, user="root")
        lab.launch_guard(node, "adoption")
        run(node, "python3", "-B", "-c", f"""
import sys
sys.path.insert(0,"/lab")
from adoption import *
binary="/usr/lib/postgresql/16/bin/postgres"
ticket=dict(scope="{SCOPE}", node="{node}", system="{original.split('|')[0]}", binary=binary,
            issued=time.monotonic(), identity=live_identity(Path("{PG}"), binary))
os.umask(0o077)
with TICKET.open("x") as f:json.dump(ticket, f)
""", user="root")
        database(node, adopt=True)
        role = "/primary" if node == "old" else "/replica"
        wait("Patroni recognized live " + node, lambda: run(node, "python3", "-c",
             f"import urllib.request; assert urllib.request.urlopen('http://127.0.0.1:8008{role}',timeout=2).status==200") == "")
        assert sql(node, "SELECT pg_postmaster_start_time()") == started[node]
        run(node, "test", "!", "-e", "/run/xz-fencing/adopt-once")
        assert not lab.permission(node, "worker")
        wait("adopt " + node, lambda: identity(node) == original and
             sql(node, "SELECT pg_is_in_recovery()") == ("f" if node == "old" else "t"))
    wait("paused roles", lambda: quorum.original(True, synchronous=False), 25)
    assert not lab.permission("old", "arm", "root")
    lease = quorum.activate()
    wait("original lease and required synchronous candidate",
         lambda: quorum.original(False, synchronous=True)["leader"][2] == lease, 40)
    assert all(sql(n, "SELECT pg_postmaster_start_time()") == started[n] for n in NAMES)
    wait("adopted replication", lambda: lab.sync("old", "next") and
         sql("old", "SELECT count(*) FROM pg_stat_replication WHERE state='streaming'") == "2")
    assert all(sql(n, "SELECT v FROM marker") == SCOPE for n in NAMES)
    for node in NAMES:
        assert sql(node, "SHOW config_file") == "/labdata/external/postgresql.conf"
        assert sql(node, "SHOW hba_file") == "/labdata/external/pg_hba.conf"
    assert sql("old", "SHOW synchronous_standby_names") != "FIRST 1 (next,aux)", "Patroni sync policy not loaded"
    print("PASS external configuration controlled by Patroni")
    # Execute the production read-only predicates against the real PG16 streams.
    ip = sql("old", "SELECT host(client_addr) FROM pg_stat_replication WHERE application_name='next'")
    statement = trio_jobs.SQL.format(sync_peer=f"application_name='next' AND client_addr='{ip}'")
    assert sql("old", statement) == "t|t|t|0|0"
    assert sql("old", statement.replace("name='next'", "name='wrong'")) == "t|t|f|0|0"
    sql("old", "CREATE DATABASE new_api OWNER new_api")
    # Observe from a separate administrator session, exactly as the supervisor does.
    holder = subprocess.Popen(["docker", "exec", "-i", "-u", "postgres", NODES["old"], "psql",
                               "-XqAtw", "-h", "127.0.0.1", "-U", "new_api", "-d", "new_api",
                               "-v", "ON_ERROR_STOP=1"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    try:
        holder.stdin.write(b"SELECT pg_advisory_lock(193333,1);\n")
        holder.stdin.flush()
        wait("unique local worker session", lambda: sql("old", statement) == "t|t|t|1|1", 10)
    finally:
        holder.communicate(timeout=10)
        assert holder.returncode == 0
    wait("released isolated job lock", lambda: sql("old", statement) == "t|t|t|0|0")

    def local_query(command, text):
        return run("old", "psql", "-XqAtw", "-d", "new_api", "-v", "ON_ERROR_STOP=1",
                   "-c", text.replace("application_name='vps-contabo'", "application_name='next'")).split("|")
    from unittest.mock import patch
    with patch.object(trio_snapshot, "STANDBY_ADDRESS", ip), patch.object(trio_snapshot, "query", local_query), \
            patch.object(trio_snapshot.os.path, "lexists", return_value=True), \
            patch.object(trio_snapshot, "trusted") as marker:
        marker.return_value.read_bytes.return_value = b'{"host":"vps"}'
        assert trio_snapshot.watermark()["cluster"] == original.split("|")[0]
    import backup_guard
    row = sql("old", backup_guard.IDENTITY.replace("application_name='vps'", "application_name='next'")
              .replace("10.79.44.1", ip)).split("|")
    proof = dict(system=original.split("|")[0], leader="vps-contabo", revision="1", lease="2")
    assert not backup_guard.validate(row, proof)
    replica = sql("next", backup_guard.IDENTITY).split("|")
    assert backup_guard.validate(replica, dict(proof, leader="vps"))
    print("PASS controlled snapshot watermark and daily backup roles")
    assert "power-enabled" not in quorum.read()
    wait("commission original writer only", lambda: lab.permission("old", "arm", "root"))
    assert not lab.permission("next", "worker")
    lab.docker_handoff("old")
    assert not lab.permission("next", "worker")
    run("old", "env", "ETCDCTL_API=3", "etcdctl", "del", "/service/" + SCOPE + "/boot-policy")
    assert not lab.permission("old", "worker")
    assert sql("old", "SELECT count(*) FROM pg_locks WHERE locktype='advisory'") == '0'
    assert identity("old") == original and writer("old")
    for node in reversed(NAMES):
        run(node, "sh", "-ec", "kill -TERM $(cat /labdata/patroni.pid)")
        wait("graceful stop " + node, lambda: run(node, "test", "!", "-f", PG + "/postmaster.pid") == "")
    for node in NAMES:
        assert run(node, "test", "!", "-e", PG + "/promote.signal") == ""
        if node == "old":
            run(node, "test", "!", "-e", PG + "/standby.signal")
        else:
            run(node, "test", "-f", PG + "/standby.signal")
        run(node, "cp", *["/labdata/legacy/" + name for name in OLD_CONFIG], PG + "/")
        run(node, "cp", "-r", "/labdata/legacy/external/.", "/labdata/external/", user="root")
        assert hashes[node] == seal(node)
        control(node, "start")
    wait("legacy replication restored", lambda: lab.sync("old", "next") and
         sql("old", "SELECT count(*) FROM pg_stat_replication WHERE state='streaming'") == "2")
    assert identity("old") == original and sql("old", "SHOW synchronous_commit") == "remote_apply"
    assert sql("old", f"SELECT pg_current_wal_flush_lsn()>='{watermark}'") == "t"
    sql("old", "INSERT INTO marker VALUES ('rollback-ok')")
    wait("post-rollback writes replicated", lambda: all(
        sql(n, "SELECT count(*) FROM marker") == "2" for n in NAMES))
    assert all(sql(n, "SELECT pg_is_in_recovery()") == 't' for n in NAMES[1:])
    lab.docker_handoff("old", legacy=True)
    replay = ("INSERT INTO billing_request_claims VALUES ('prior','repeat',2) "
              "ON CONFLICT DO NOTHING RETURNING request_id")
    assert sql("old", replay) == ""
    assert all(sql(n, "SELECT request_id FROM billing_request_claims WHERE digest='prior'") == "pre-release"
               for n in NAMES)
    print("PASS original claim remains unique across Worker migration and legacy rollback")
    print("PASS unchanged cluster identity, timeline, configuration checksums and data continuity")


if __name__ == "__main__":
    if not __debug__:
        sys.exit("verification requires assertions")
    try:
        rehearsal()
    except Exception:
        for n in NODES:
            with suppress(RuntimeError, subprocess.TimeoutExpired):
                print(n, run(n, "sh", "-c", "tail -n 4 /labdata/initial.log /labdata/legacy.log /labdata/patroni.log 2>/dev/null || true"))
        raise
    finally:
        for cid in NODES.values():
            obj, = json.loads(docker("inspect", cid))
            if obj["Id"] == cid and obj["Config"]["Labels"].get("xz.rehearsal") == SCOPE:
                docker("rm", "-fv", cid)
        if NODES:
            docker("network", "rm", lab.NETWORK)
