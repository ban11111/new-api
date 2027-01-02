#!/bin/bash
# Run as postgres inside a disposable --network none container only.
set -euo pipefail
test -e /.dockerenv && test "$(id -un)" = postgres && test "$(ls /sys/class/net)" = lo || exit 2
umask 077
export PGDATA=$(mktemp -d)
export PGHOST=$PGDATA
export PGPORT=15432
initdb --auth-local=peer --auth-host=scram-sha-256 >/dev/null
cd "$PGDATA"
openssl req -new -x509 -nodes -newkey rsa:2048 -days 1 -subj /CN=lab -keyout server.key -out server.crt 2>/dev/null
echo "standby_local postgres postgres" >pg_ident.conf
python3 -IB /lab/candidate_hba.py "$1" "$2" >pg_hba.conf
echo "xz_stream_local postgres starlace_stream" >>pg_ident.conf
echo "local replication starlace_stream peer map=xz_stream_local" >>pg_hba.conf
sed -i '1i hostssl postgres starlace_stream 127.0.0.1/32 scram-sha-256' pg_hba.conf
pg_ctl -o "-c ssl=on -c listen_addresses=127.0.0.1 -k $PGHOST" -l server.log -w start >/dev/null
trap 'pg_ctl -m fast -w stop >/dev/null' EXIT
export PGPASSWORD=$(openssl rand -hex 32)
psql -qwX -v ON_ERROR_STOP=1 postgres <<'SQL'
\getenv p PGPASSWORD
CREATE ROLE starlace_stream LOGIN REPLICATION PASSWORD :'p';
CREATE ROLE new_api LOGIN PASSWORD :'p';
CREATE ROLE fde_dashboard LOGIN PASSWORD :'p';
CREATE ROLE fde_app LOGIN PASSWORD :'p';
CREATE DATABASE new_api;
CREATE DATABASE fde;
SQL
test "$(psql -XAtw postgres -c 'select count(*) from pg_hba_file_rules where error is null')" = 15
test "$(psql -XAtw postgres -c 'show server_version_num')" = 160016
export PATH=/usr/lib/postgresql/16/bin:$PATH
python3 -IB - <<'PY'
import os,sys
from pathlib import Path
sys.path.insert(0,"/lab")
from controlled_start import replication_runtime
root=Path(os.environ["PGDATA"])
source=root/"protected"
source.write_text("private")
dest=root/"runtime"
dest.symlink_to(source)
pg=dict(pgpass=str(dest),authentication=dict(replication=dict(username="starlace_stream",sslmode="verify-full")))
replication_runtime(pg,source)
assert pg["authentication"]["rewind"] == pg["authentication"]["replication"]
assert pg["use_unix_socket_repl"] and not dest.is_symlink() and dest.read_bytes()==source.read_bytes()
assert dest.stat().st_mode & 0o777 == 0o600
dest.write_text("changed")
assert source.read_text()=="private"
source.chmod(0o644)
try:
    replication_runtime(pg,source)
except PermissionError:
    pass
else:
    raise AssertionError("accepted insecure file")
PY
PGSSLMODE=verify-full psql -XAtw -U starlace_stream -d "replication=true" -c IDENTIFY_SYSTEM >/dev/null
if psql -XAtw -U starlace_stream -d postgres -c 'select 1' 2>/dev/null; then exit 1; fi
export PGHOST=127.0.0.1
test "$(PGSSLMODE=require psql -XAtw -U starlace_stream -d postgres -c "select pg_is_in_recovery(),current_user,has_function_privilege('pg_read_binary_file(text)','execute')")" = 'f|starlace_stream|f'
for spec in 'new_api new_api disable' 'new_api new_api require' 'fde fde_dashboard require' 'fde fde_app disable';do
 read -r db role mode <<<"$spec"
 test "$(PGSSLMODE=$mode psql -XAtw -U "$role" -d "$db" -c 'select current_user')" = "$role"
done
for spec in 'postgres starlace_stream disable' 'new_api starlace_stream require' 'fde fde_dashboard disable' 'fde new_api require' 'new_api fde_app disable' 'postgres postgres require';do
 read -r db role mode <<<"$spec"
 if PGSSLMODE=$mode psql -XAtw -U "$role" -d "$db" -c 'select current_user' 2>failure; then exit 1; fi
 grep -q 'pg_hba.conf rejects connection' failure
done
echo 'PASS PostgreSQL 16.16 HBA, SCRAM, TLS, rejected cross-role and plaintext dashboard'
