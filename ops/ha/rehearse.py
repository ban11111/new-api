"""Run a disposable three-node cluster. No published ports, real accounts or production access."""

import json
import secrets
import selectors
from contextlib import ExitStack
import subprocess as sp
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
IMAGE = "xz-ha-rehearsal:pg16"
NAMES = ("old", "next", "aux")
NETWORK = "xz-lab-" + secrets.token_hex(6)
NODES = {}
PROVIDER = "contabo" if "--contabo" in sys.argv else "orange"
STACK = ExitStack()
SCOPE = NETWORK.replace("-", "")
WORKER = Path(sys.argv[1]).resolve()
PROBE = WORKER.with_name("probe")
PREVIOUS = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 and not sys.argv[2].startswith("--") else WORKER


def docker(*args, data=None, timeout=45):
    result = sp.run(
        ["docker", *args],
        input=data,
        text=True,
        capture_output=True,
        timeout=timeout,
        check=False,
    )
    if result.returncode:
        raise RuntimeError(args[0] + ": " + result.stderr[-350:])
    return result.stdout.strip()


def run(name, *args, user="postgres", data=None, background=False, timeout=15):
    return docker(
        "exec",
        "-d" if background else "-i",
        "-u",
        user,
        NODES[name],
        *args,
        data=data,
        timeout=timeout,
    )


def wait(label, predicate, seconds=90):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            if predicate():
                print("PASS", label, flush=True)
                return
        except (RuntimeError, sp.TimeoutExpired):
            pass
        time.sleep(1)
    raise RuntimeError("timeout: " + label)


def sql(name, statement, *, proxy=False):
    return run(
        name,
        "psql",
        "-XqAtw",
        "-v",
        "ON_ERROR_STOP=1",
        "-h",
        "127.0.0.1",
        "-p",
        "6432" if proxy else "5432",
        "-d",
        "postgres",
        "-c",
        statement,
        timeout=6,
    )


def create():
    docker("network", "create", "--internal", NETWORK)
    for node in NAMES:
        NODES[node] = docker(
            "run",
            "-d",
            "--init",
            "--network",
            NETWORK,
            "--network-alias",
            node,
            "--label",
            "xz.rehearsal=" + SCOPE,
            "--restart=no",
            "--mount",
            f"type=bind,src={HERE},dst=/lab,readonly",
            "--volume", "/run/xz-worker-pg",
            "--mount",
            f"type=bind,src={WORKER},dst=/worker,readonly",
            "--mount",
            f"type=bind,src={PROBE},dst=/probe,readonly",
            "--mount",
            f"type=bind,src={PREVIOUS},dst=/previous,readonly",
            "--entrypoint",
            "sleep",
            IMAGE,
            "infinity",
        )
        run(
            node,
            "install",
            "-d",
            "-o",
            "postgres",
            "/run/background",
            "/labdata",
            user="root",
        )
    for node in NAMES:
        run(node, "sh", "/lab/lab_tls.sh")
        run(node, "mkdir", "-m700", "/labdata/rejoin")
        etcd(node)
        worker_socket(node)
    run(
        "aux",
        "redis-server",
        "--bind",
        "0.0.0.0",
        "--protected-mode",
        "no",
        "--dir",
        "/labdata",
        background=True,
    )
    wait(
        "three voters",
        lambda: (
            run(
                "aux",
                "env",
                "ETCDCTL_API=3",
                "etcdctl",
                "endpoint",
                "health",
                "--cluster",
            )
            == ""
        ),
    )


def etcd(name):
    peers = ",".join(f"{n}=http://{n}:2380" for n in NAMES)
    run(
        name,
        "sh",
        "-c",
        f"exec etcd --name {name} --data-dir /labdata/etcd --pre-vote=true --heartbeat-interval=300 --election-timeout=3000 "
        f"--initial-cluster {peers} --initial-cluster-token {SCOPE} "
        "--listen-peer-urls http://0.0.0.0:2380 --listen-client-urls http://0.0.0.0:2379,https://127.0.0.1:2378 "
        "--cert-file /labdata/tls/server.pem --key-file /labdata/tls/server.key "
        "--trusted-ca-file /labdata/tls/etcd-ca.pem --client-cert-auth "
        f"--initial-advertise-peer-urls http://{name}:2380 --advertise-client-urls http://{name}:2379 "
        ">>/labdata/etcd.log 2>&1",
        background=True,
    )


def database(name, *, adopt=False):
    # No credentials or routable services in this private, standalone lab.
    cfg = {
        "scope": SCOPE,
        "name": name,
        "rejoin": {"root": "/labdata/rejoin", "peers": {n: [n,5432] for n in ("old","next")}},
        "etcd3": {"hosts": [n + ":2379" for n in NAMES]},
        "restapi": {"listen": "0.0.0.0:8008", "connect_address": name + ":8008"},
        "tags": {"nofailover": name == "aux"},
        "bootstrap": {
            "initdb": [
                "data-checksums",
                {"auth-local": "trust"},
                {"auth-host": "trust"},
            ],
            "dcs": {
                "ttl": 20,
                "loop_wait": 3,
                "retry_timeout": 5,
                "synchronous_mode": True,
                "synchronous_mode_strict": True,
                "synchronous_node_count": 1,
                "check_timeline": True,
                "failsafe_mode": False,
                "postgresql": {
                    "use_pg_rewind": True,
                    "use_slots": True,
                    "parameters": {
                        "synchronous_commit": "remote_apply",
                        "wal_log_hints": "on",
                        "wal_sender_timeout": "10s",
                        "max_connections": 120,
                    },
                },
            },
        },
        "postgresql": {
            "listen": "0.0.0.0:5432",
            "connect_address": name + ":5432",
            "data_dir": "/labdata/pg",
            "bin_dir": "/usr/lib/postgresql/16/bin",
            "pg_hba": [
                "local all all trust",
                "host replication replicator all trust",
                "host all all all trust",
            ],
            "authentication": {
                "superuser": {"username": "postgres"},
                "replication": {"username": "replicator"},
            },
            "pre_promote": f"/usr/bin/python3 /lab/pre_promote.py {SCOPE} {name}",
        },
    }
    command = "patroni /labdata/patroni.yml"
    if adopt:
        del cfg["bootstrap"]["initdb"]
        cfg["postgresql"].update(config_dir="/labdata/managed", parameters={
            "hba_file": "/labdata/external/pg_hba.conf", "ident_file": "/labdata/external/pg_ident.conf"})
        del cfg["postgresql"]["pg_hba"]
        command = "python3 -B /lab/controlled_start.py /labdata/patroni.yml /labdata/adopt.yml"
    run(name, "sh", "-c", "cat >/labdata/patroni.yml", data=json.dumps(cfg))
    run(
        name,
        "sh",
        "-c",
        f"echo $$ >/labdata/patroni.pid; exec {command} >>/labdata/patroni.log 2>&1",
        background=True,
    )


def seed_runtime():
    sql("old", """
        BEGIN;
        INSERT INTO channels (id,type,key,name,base_url,status,channel_info)
          VALUES (1,1,'lab-only','fixture','https://example.org',1,'{}');
        INSERT INTO runtime_revisions (revision,actor,created_at,body) VALUES (1,0,1,
          '{"Commerce":true,"Inventory":true,
            "Sources":{"https://example.org":{"Channel":1,"Account":"lab","Mode":"shadow","Unit":"USD"}},
            "TextTopic":{"chat_id":-1,"message_thread_id":1},
            "InventoryTopic":{"chat_id":-1,"message_thread_id":2}}');
        COMMIT;
    """)


def docker_handoff(node, *, legacy=False):
    # This volume is created by the disposable database container, never by the host.
    db, = json.loads(docker("inspect", NODES[node]))
    assert db["Config"]["Labels"]["xz.rehearsal"] == SCOPE
    volume, = [m["Name"] for m in db["Mounts"] if m["Type"] == "volume" and m["Destination"] == "/run/xz-worker-pg"]
    if not legacy:
        assert permission(node, "worker")
    assert sql(node, "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1") == "0"
    cid = docker("create", "--label", "xz.rehearsal=" + SCOPE, "--network", NETWORK, "--restart=no",
                 "--user", "postgres", "--cap-drop=ALL", "--security-opt=no-new-privileges:true",
                 "--mount", f"type=volume,src={volume},dst=/run/xz-worker-pg,readonly",
                 "--mount", f"type=bind,src={PREVIOUS if legacy else WORKER},dst=/worker,readonly",
                 "--tmpfs", "/run/background:mode=0700,uid=999,gid=999,size=1m", "-w", "/tmp",
                 "-e", "NODE_TYPE=worker", "-e", "NODE_NAME=docker-" + node, "-e", "GIN_MODE=release",
                 "-e", "SQL_DSN=postgres://postgres@/postgres?sslmode=disable&host=%2Frun%2Fxz-worker-pg&port=15432",
                 "-e", "REDIS_CONN_STRING=redis://aux:6379", "-e", "TEXT_ALERT_BOT_TOKEN=disabled",
                 "-e", "TEXT_ALERT_CHAT_ID=disabled", "-e", "INVENTORY_ALERT_FILE=/tmp/lab-inventory.json",
                 "--entrypoint", "/bin/sh", IMAGE, "-ec", """echo '["disabled","-1"]' >/tmp/lab-inventory.json
exec /worker""")
    try:
        obj, = json.loads(docker("inspect", cid))
        assert obj["State"]["Status"] == "created" and obj["HostConfig"]["RestartPolicy"]["Name"] == "no"
        assert writer(node) and (legacy or permission(node, "worker"))
        docker("start", cid)
        wait("isolated Docker Worker on " + node, lambda:
             docker("exec", cid, "test", "-s", "/run/background/ready") == "" and
             sql(node, "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1 AND granted") == "1", 30)
        docker("stop", "--timeout=-1", cid, timeout=60)
        obj, = json.loads(docker("inspect", cid))
        assert obj["State"]["ExitCode"] == 0 and not obj["State"]["OOMKilled"] and not obj["RestartCount"]
        assert sql(node, "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1") == "0"
        print("PASS Docker Worker drained and released one lock on", node)
    except Exception:
        print(docker("logs", "--tail=3", cid)[-300:])
        raise
    finally:
        docker("rm", "-fv", cid)


def services(name):
    if name == "aux":
        launch_guard("aux", "route")
    script = f"""
import sys
sys.path.insert(0,"/lab")
from writer_proxy import serve, Path
serve("{SCOPE}","{name}",{{"old":"old:5432","next":"next:5432"}},"/usr/sbin/haproxy",6432,Path("/labdata"))
"""
    run(name, "sh", "-c", 'exec python3 -B -c "$1" >/labdata/proxy.log 2>&1',
        "sh", script, background=True)
    start_worker(name)


def worker_socket(node):
    run(node, "install", "-d", "-o", "postgres", "-m", "700", "/run/xz-worker-pg", user="root")
    sock = "/run/xz-worker-pg/.s.PGSQL.15432"
    run(node, "sh", "-c", f"umask 077; rm -f {sock}; exec systemd-socket-activate -l {sock} "
        "/usr/lib/systemd/systemd-socket-proxyd --connections-max=100 127.0.0.1:5432 "
        ">/labdata/local-socket.log 2>&1", background=True)
    wait("local worker socket " + node, lambda: run(node, "test", "-S", sock) == "", 10)


def start_worker(name, binary="/worker"):
    run(
        name,
        "sh",
        "-c",
        f"""cd /labdata
export NODE_TYPE=worker NODE_NAME=lab-{name} GIN_MODE=release
export SQL_DSN='postgres://postgres@/postgres?sslmode=disable&host=%2Frun%2Fxz-worker-pg&port=15432'
export REDIS_CONN_STRING=redis://aux:6379 TEXT_ALERT_BOT_TOKEN=disabled TEXT_ALERT_CHAT_ID=disabled
export INVENTORY_ALERT_FILE=/labdata/lab-inventory.json
echo '["disabled","-1"]' > "$INVENTORY_ALERT_FILE"
echo $$ >/labdata/guard.pid
exec python3 /lab/worker_guard.py {SCOPE} {name} {binary} >>/labdata/worker.log 2>&1""",
        background=True,
    )


def writer(name):
    return sql(name, "SELECT NOT pg_is_in_recovery()") == "t"


def sync(name, peer):
    return (
        sql(
            name,
            f"SELECT count(*) FROM pg_stat_replication WHERE application_name='{peer}' "
            "AND state='streaming' AND sync_state='sync'",
        )
        == "1"
    )


def worker(name):
    run(name, "test", "-s", "/run/background/ready")
    return (
        sql(
            name,
            "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1 "
            "AND objsubid=2 AND locktype='advisory' AND granted",
        )
        == "1"
    )


def billing(node, phase):
    run(
        node,
        "sh",
        "-c",
        f"cd /labdata && REHEARSAL_SCOPE={SCOPE} REHEARSAL_BILLING_PHASE={phase} /probe -test.run ^TestFailoverBilling$ -test.v > billing.log 2>&1 || (tail -15 billing.log >&2; exit 1)",
    )
    assert "PASS: TestFailoverBilling" in run(
        node, "tail", "-4", "/labdata/billing.log"
    )
    print("PASS wallet, token and subscription " + phase, flush=True)


def permission(node, action, user="postgres"):
    code = (f"from pre_promote import authorize; print(authorize('{SCOPE}', '{node}', '{action}'))")
    return run(node, "sh", "-c", 'cd /lab && python3 -B -c "' + code + '"', user=user) == "True"


def launch_guard(node, mode):
    run(node, "sh", "-c", f"exec python3 -B /lab/lab_broker.py {SCOPE} {PROVIDER} {node} {mode} "
        ">>/labdata/broker.log 2>&1", user="root", background=True)
    wait("broker socket " + node, lambda: run(node, "test", "-S", "/run/xz-fencing/broker.sock") == "")


def cold_start():
    old = NODES["old"]
    docker("start", old)
    run("old", "install", "-d", "-o", "postgres", "/run/background", user="root")
    run("old", "rm", "-f", "/run/background/ready")
    launch_guard("old", "cold")
    worker_socket("old")
    run("old", "sh", "-c", "exec python3 -B /lab/controlled_start.py /labdata/patroni.yml "
        "/labdata/replica.yml >/labdata/cold.log 2>&1", background=True)
    start_worker("old")
    wait("unexpected reboot held without quorum", lambda: "boot held" in run("old", "cat", "/labdata/cold.log"), 12)
    assert not permission("old", "worker")
    assert not permission("old", "promote")
    assert run("old", "test", "!", "-e", "/run/background/ready") == ""
    assert run("old", "sh", "-c", "pg_isready -h 127.0.0.1 -p 5432 >/dev/null; test $? = 2") == ""
    assert run("old", "sh", "-c", "test ! -e /labdata/replica.yml") == ""


def partition(broker, provider):
    old = NODES["old"]

    def inspect_old():
        obj, = json.loads(docker("inspect", old))
        if obj["Id"] != old or obj["Config"]["Labels"]["xz.rehearsal"] != SCOPE:
            raise RuntimeError("unexpected lab resource")
        return obj

    with selectors.DefaultSelector() as events:
        events.register(broker.stdout, selectors.EVENT_READ)
        if not events.select(10) or broker.stdout.readline().strip() != "ready":
            raise RuntimeError("broker did not initialize")
        address = inspect_old()["NetworkSettings"]["Networks"][NETWORK]["IPAddress"]
        for node in ("next", "aux"):
            run(node, "python3", "-B", "/lab/lab_broker.py", SCOPE, PROVIDER, node,
                "observe-" + address, user="root", background=True)
        docker("network", "disconnect", NETWORK, old)
        started = time.monotonic()
        attempts = 0
        isolated = inspect_old()
        assert not isolated["NetworkSettings"]["Networks"] and isolated["State"]["Running"]
        print("PASS old disconnected while still powered on", provider)
        refused = False
        reads = 0
        holds = 0
        deadline = time.monotonic() + 210
        while time.monotonic() < deadline and events.select(75):
            line = broker.stdout.readline()
            if not line or line.strip() == "promoted":
                break
            request = json.loads(line)
            obj = inspect_old()
            off = obj["State"]["Status"] == "exited" and not obj["State"]["Running"]
            if request == {"power": 11}:
                attempts += 1
                assert attempts == 1 and refused and not off and time.monotonic() - started >= 45
                assert "promotion denied" in run("next", "tail", "-100", "/labdata/patroni.log")
                assert not writer("next") and not writer("aux")
                assert run("next", "test", "!", "-e", "/run/background/ready") == ""
                for n in ("next","aux"):
                    assert run(n, "sh", "-c", "pg_isready -t 2 -h 127.0.0.1 -p 6432 >/dev/null; test $? = 2") == ""
                print("PASS both survivor proxies closed before fencing")
                assert obj["HostConfig"]["RestartPolicy"]["Name"] == "no"
                docker("kill", old)
                cold_start()
                assert not writer("next") and not writer("aux")
                assert inspect_old()["State"]["Running"]
                docker("kill", old)
                reply = True
                print("PASS paired witnesses, single simulated power action, unexpected restart held")
            elif request == {"restart": 11}:
                reply = obj["HostConfig"]["RestartPolicy"]["Name"] == "no"
                holds += int(reply and off)
            else:
                assert request == {"provider": provider, "number": 11}
                state = "stopped" if off else "running"
                reply = {"name": "old", "status": state}
                if provider == "orange":
                    status = "stopped" if off else "started"
                    reply.update(id=11, status=status, real_status=status, is_processing=False,
                                 ips=[{"ip": "192.0.2.11"}])
                else:
                    reply.update(instanceId=11, ipConfig={"v4": {"ip": "192.0.2.11"}})
                reads += int(off)
            broker.stdin.write(json.dumps(reply) + "\n")
            broker.stdin.flush()
            if not off and time.monotonic() - started < 45:
                refused = True
        if not refused or attempts != 1 or reads < 2 or holds < 2 or line.strip() != "promoted":
            raise RuntimeError("missing independent evidence")
        print("PASS two stopped observations and restart inhibition")


def exercise():
    create()
    cluster = str(json.loads(run("next", "env", "ETCDCTL_API=3", "etcdctl", "endpoint", "status",
                                 "-w", "json"))[0]["Status"]["header"]["cluster_id"])
    run("next", "python3", "-B", "-c", f"""
import sys, ssl
from pathlib import Path
from urllib.request import urlopen
sys.path.insert(0, "/lab")
from broker import etcd_client
directory = Path("/labdata/tls")
ctx = ssl.create_default_context(cafile=str(directory/"etcd-ca.pem"))
try:
    urlopen("https://127.0.0.1:2378/health", context=ctx, timeout=2)
except OSError:
    pass
else:
    raise RuntimeError("client certificate not required")
body = {{"success": [{{"request_range": {{"key":"YQ=="}}}}]}}
etcd_client(directory, "{cluster}", 2378)(body)
try:
    etcd_client(directory, "wrong", 2378)(body)
except ValueError:
    pass
else:
    raise RuntimeError("wrong cluster accepted")
""")
    print("PASS mTLS rejects missing client certificate and wrong cluster")
    database("old")
    wait("initial writer", lambda: writer("old"))
    database("next")
    wait("synchronous standby", lambda: sync("old", "next"))
    database("aux")
    wait(
        "third streaming member",
        lambda: (
            sql(
                "old",
                "SELECT count(*) FROM pg_stat_replication WHERE state='streaming'",
            )
            == "2"
        ),
    )
    system = sql("next", "SELECT system_identifier FROM pg_control_system()")
    assert sql("old", "SELECT system_identifier FROM pg_control_system()") == system
    for node in NAMES:
        for path, value in (("scope", SCOPE), ("system", system), ("cluster", cluster)):
            run(node, "sh", "-c", "cat >/run/lab-" + path, data=value, user="root")
    launch_guard("old", "seed")
    broker = STACK.enter_context(sp.Popen(["docker", "exec", "-i", "-u", "root", NODES["next"],
        "python3", "-B", "/lab/lab_broker.py", SCOPE, PROVIDER, "next", "candidate"],
        stdin=sp.PIPE, stdout=sp.PIPE, text=True))
    STACK.callback(broker.terminate)
    for node in ("old", "next"):
        wait("commission " + node, lambda: permission(node, "arm", "root"))
    result = run("old", "env", "TEST_POSTGRES_DSN=postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable",
                 "/probe", "-test.run", "^(TestWorkerOwnership|TestJobDrain)$", "-test.v")
    assert "--- PASS: TestWorkerOwnership" in result and "--- PASS: TestJobDrain" in result
    print("PASS independent job locks, read-only rejection, lost lock and drain")
    # A fresh cluster has no runtime revision. Require fail-closed startup
    # after migrations, then seed only the disposable database.
    start_worker("old", "/previous")
    wait("empty runtime rejected", lambda: "invalid runtime configuration" in
         run("old", "tail", "-10", "/labdata/worker.log") and
         "worker exited" in run("old", "tail", "-10", "/labdata/worker.log"))
    assert sql("old", "SELECT count(*) FROM runtime_revisions") == "0"
    seed_runtime()
    if PREVIOUS != WORKER:
        start_worker("old", "/previous")
        wait("previous release schema", lambda: worker("old"))
        assert sql("old", "SELECT to_regclass('billing_request_claims') IS NULL") == "t"
        run("old", "sh", "-c", "kill -TERM $(cat /labdata/guard.pid)")
        wait(
            "previous worker drained",
            lambda: (
                sql(
                    "old",
                    "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1",
                )
                == "0"
                and run("old", "test", "!", "-f", "/run/background/ready") == ""
            ),
        )
    docker_handoff("old")
    for n in NAMES:
        services(n)
    wait("initial real worker", lambda: worker("old"))
    wait(
        "through both surviving proxies",
        lambda: all(
            sql(n, "SELECT NOT pg_is_in_recovery()", proxy=True) == "t"
            for n in NAMES[1:]
        ),
    )
    sql(
        "old",
        f"CREATE TABLE lab_cluster (scope text); INSERT INTO lab_cluster VALUES ('{SCOPE}')",
    )
    billing("aux", "before")
    assert sync("old", "next")
    assert sql("old", "SHOW synchronous_commit") == "remote_apply"
    partition(broker, PROVIDER)
    wait("new primary after confirmed stop", lambda: writer("next"))
    wait("synchronous replica after promotion", lambda: sync("next", "aux"))
    wait("new real worker", lambda: worker("next"))
    run("next", "sh", "-c", "kill -TERM $(cat /labdata/guard.pid)")
    wait("candidate released the lock", lambda: sql("next", "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1") == "0"
         and run("next", "test", "!", "-e", "/run/background/ready") == "")
    docker_handoff("next")
    start_worker("next")
    wait("candidate resumed exclusive work", lambda: worker("next"))
    wait(
        "survivor proxy follows new primary",
        lambda: sql("aux", "SELECT NOT pg_is_in_recovery()", proxy=True) == "t",
    )
    assert sql("next", "SELECT system_identifier FROM pg_control_system()") == system
    wait("timeline advanced", lambda: sql("next", "SELECT timeline_id > 1 FROM pg_control_checkpoint()") == "t")
    print("PASS promoted timeline and original database identity")
    billing("next", "after")
    old = NODES["old"]
    cold_start()
    docker("network", "connect", "--alias", "old", NETWORK, old)
    run("old", "install", "-d", "-o", "postgres", "/run/background", user="root")
    run("old", "rm", "-f", "/run/background/ready")
    etcd("old")
    wait(
        "old primary rejoins read-only",
        lambda: (
            sql("old", "SELECT pg_is_in_recovery()") == "t"
            and sql(
                "next",
                "SELECT count(*) FROM pg_stat_replication WHERE state='streaming'",
            )
            == "2"
        ),
    )
    live = json.loads(run("old", "cat", "/labdata/replica.yml"))
    assert live["postgresql"]["data_dir"].startswith("/labdata/rejoin/replica-")
    run("old","test","-f","/labdata/pg/global/pg_control")
    print("PASS preserved original timeline and verified new replica copy")
    assert live["tags"]["nofailover"] and live["postgresql"]["pre_promote"] == "/bin/false"
    assert sql("old", "SELECT count(*) FROM pg_stat_wal_receiver WHERE status='streaming'") == "1"
    assert not permission("old", "worker")
    assert not permission("old", "promote")
    assert permission("next", "worker")
    print("PASS old cannot promote or run Worker after quorum returns")
    sql("next", "CREATE TABLE lab_rejoin (id int); INSERT INTO lab_rejoin VALUES(1)")
    wait(
        "old follows new writes", lambda: sql("old", "SELECT id FROM lab_rejoin") == "1"
    )
    assert worker("next") and all(
        run(n, "sh", "-c", "test ! -e /run/background/ready") == ""
        for n in ["old", "aux"]
    )
    assert sql("old", "SHOW transaction_read_only") == "on"
    assert sql("old", "SELECT system_identifier FROM pg_control_system()") == system
    assert sql("old", "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1") == "0"
    billing("aux", "after")
    print("PASS one worker after rejoin", flush=True)
    for voter in ("old", "aux"):
        docker("pause", NODES[voter])
    try:
        wait(
            "minority writer demotes and worker stops",
            lambda: (
                run("next", "test", "!", "-e", "/run/background/ready") == ""
                and sql("next", "SELECT pg_is_in_recovery()") == "t"
                and sql(
                    "next",
                    "SELECT count(*) FROM pg_locks WHERE classid=193333 AND objid=1",
                )
                == "0"
            ),
            70,
        )
    finally:
        for voter in ("old", "aux"):
            docker("unpause", NODES[voter])


if __name__ == "__main__":
    if not __debug__ or not all(p.is_file() for p in [WORKER, PREVIOUS, PROBE]):
        sys.exit("require a Linux worker binary and enabled checks")
    try:
        exercise()
    except Exception:
        for node in NODES:
            try:
                print(node, run(node, "sh", "-c", "tail -n 5 /labdata/proxy.log /labdata/cold.log /labdata/broker.log /labdata/etcd.log /labdata/patroni.log 2>/dev/null || true", timeout=3))
                print(node, run(node, "tail", "-4", "/labdata/worker.log", timeout=3))
            except (RuntimeError, sp.TimeoutExpired):
                pass
        raise
    finally:
        STACK.close()
        for cid in NODES.values():
            docker("rm", "-fv", cid)
        if NODES:
            docker("network", "rm", NETWORK)
