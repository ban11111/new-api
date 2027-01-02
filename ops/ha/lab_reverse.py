"""Isolated PG16.16 physical replication and restart-proof regression."""
import json
import secrets

import rehearse as lab
import sys
sys.path.insert(0, str(lab.HERE.parent / "rollout"))
import cutover_reverse as reverse
from rehearse_rollback import control, PG, sql, wait, run


def main():
    lab.create()
    run("old", "initdb", "-D", PG, "-A", "trust", "--no-sync")
    run("old", "sh", "-ec", """echo "listen_addresses='*'" >> /labdata/pg/postgresql.conf
echo 'host replication starlace_stream all trust' >> /labdata/pg/pg_hba.conf
echo 'host all all all trust' >> /labdata/pg/pg_hba.conf""")
    control("old", "start")
    password = secrets.token_hex(24)
    run("old", "psql", "-Xqw", "-v", "ON_ERROR_STOP=1", "postgres",
        data=f"CREATE ROLE starlace_stream REPLICATION LOGIN PASSWORD '{password}';")
    for host in ("next", "aux"):
        run(host, "pg_basebackup", "-D", PG, "-d", f"host=old user=starlace_stream application_name={host}",
            "-R", "-X", "stream", "--no-sync", "-c", "fast", timeout=60)
    run("next", "sh", "-ec", """cd /labdata/tls
printf 'subjectAltName=DNS:next\\nextendedKeyUsage=serverAuth\\n' >ext
openssl x509 -req -in server.csr -CA etcd-ca.pem -CAkey ca.key -CAcreateserial -extfile ext -days 1 -out reverse.pem
echo "ssl=on
ssl_cert_file='/labdata/tls/reverse.pem'
ssl_key_file='/labdata/tls/server.key'" >> /labdata/pg/postgresql.conf
printf 'local all all trust\\nhost all all 127.0.0.1/32 trust\\nhost replication all all reject\\n' >/labdata/pg/pg_hba.conf""")
    for host in ("next", "aux"):
        control(host, "start")
    ca = run("next", "cat", "/labdata/tls/etcd-ca.pem")
    sql("old", "CREATE TABLE wal_page AS SELECT generate_series(1, 2048) AS i; CHECKPOINT")
    system = sql("old", "SELECT system_identifier FROM pg_control_system()")
    pos = sql("old", "SELECT pg_current_wal_flush_lsn()")
    wait("replicas applied", lambda: all(sql(n, f"select pg_last_wal_replay_lsn()>='{pos}'") == "t"
                                         for n in ("next", "aux")))
    for host in ("old", "aux"):
        run(host, "sh", "-ec", "umask 077; cat >/labdata/roots.pem", data=ca + "\n")
        run(host, "sh", "-ec", "umask 077; cat >/labdata/pass",
            data="next:5432:replication:starlace_stream:" + password + "\n")
    program = """import sys; from pathlib import Path
sys.path.insert(0,'/lab')
from reverse_stream import verify
verify(Path('/labdata/pg'),'next',5432,'starlace_stream','/labdata/roots.pem','/labdata/pass',sys.argv[1],1,sys.argv[2])"""
    # Have PostgreSQL itself parse the exact production-only rules without
    # enabling those addresses in the test network.
    hba_path = "/labdata/external/pg_hba.conf"
    previous = run("next", "cat", hba_path) + "\n"
    # The test harness uses loopback SQL. Inspect the file before loading
    # so the test control connection remains available.
    reverse.jobs.query = lambda database, statement, node: sql("next", statement)
    previous = previous.replace("host all all 127.0.0.1/32 trust\n", "")
    run("next", "sh", "-ec", "cat >"+hba_path, data=reverse.PREFIX.decode() + previous)
    reverse.hba(True)
    run("next", "sh", "-ec", "cat >"+hba_path, data=previous)
    reverse.hba(False)
    run("next", "sed", "-i", "1ihost all all 127.0.0.1/32 trust", hba_path)
    print("PASS PG16 parsed both /32 TLS rules and no residual access")
    for mode in ("sealed", "open", "sealed"):
        if mode == "open":
            run("next", "sed", "-i", "1ihostssl replication starlace_stream all scram-sha-256",
                "/labdata/external/pg_hba.conf")
        else:
            run("next", "sed", "-i", "/^hostssl replication/d", "/labdata/external/pg_hba.conf")
        before = sql("next", "select pg_conf_load_time()")
        sql("next", "select pg_reload_conf()")
        wait("HBA reload", lambda: sql("next", "select pg_conf_load_time()") != before)
        for host in ("old", "aux"):
            try:
                run(host, "python3", "-IB", "-c", program, system, pos)
            except RuntimeError as error:
                if mode != "sealed" or "rejects replication connection" not in str(error):
                    raise
            else:
                assert mode == "open"
            print("PASS", host, mode)
        assert sql("next", "select pg_is_in_recovery() and not exists(select from pg_replication_slots)") == "t"
    control("old", "stop")
    assert sql("next", "select pg_last_wal_receive_lsn()>=pg_last_wal_replay_lsn()") == "t"
    control("next", "stop")
    control("next", "start")
    print("after isolated restart", sql("next", "select pg_last_wal_receive_lsn(),pg_last_wal_replay_lsn()"))


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("assertions required")
    try:
        main()
    finally:
        for cid in lab.NODES.values():
            obj, = json.loads(lab.docker("inspect", cid))
            if obj["Id"] == cid and obj["Config"]["Labels"].get("xz.rehearsal") == lab.SCOPE:
                lab.docker("rm", "-fv", cid)
        if lab.NODES:
            lab.docker("network", "rm", lab.NETWORK)
