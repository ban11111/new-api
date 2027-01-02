"""Expand the schema before the first Web that accepts idempotency keys."""
import os
from pathlib import Path
import sys
import time

if __name__ == "__main__":
    sys.path.insert(0, "/opt/xingzhi/rollout-trio")

from controller import Journal, require
from trio_manifest import ROOT, approved, key, trusted
import trio_jobs
import trio_snapshot


EXPAND = """
BEGIN;
SET LOCAL lock_timeout='2s';
SET LOCAL statement_timeout='6s';
SET LOCAL synchronous_commit='remote_apply';
SET LOCAL ROLE new_api;
CREATE TABLE IF NOT EXISTS public.billing_request_claims (
 digest varchar(64) PRIMARY KEY, request_id varchar(128) NOT NULL, created_at bigint
);
DO $verify$
DECLARE target regclass := 'public.billing_request_claims'::regclass;
BEGIN
 IF NOT EXISTS (SELECT FROM pg_class WHERE oid=target AND relkind='r' AND relpersistence='p'
                AND relowner=current_user::regrole AND NOT relrowsecurity AND NOT relhastriggers)
    OR (SELECT array_agg(attname||':'||format_type(atttypid,atttypmod)||':'||attnotnull::text
                         ORDER BY attnum) FROM pg_attribute
        WHERE attrelid=target AND attnum>0 AND NOT attisdropped)
        IS DISTINCT FROM ARRAY['digest:character varying(64):true',
                               'request_id:character varying(128):true','created_at:bigint:false']
    OR NOT EXISTS (SELECT FROM pg_index i JOIN pg_attribute a ON a.attrelid=i.indrelid
                   AND a.attnum=i.indkey[0] WHERE indrelid=target AND indisprimary AND indisvalid
                   AND indisready AND indimmediate AND indnkeyatts=1 AND a.attname='digest')
    OR (SELECT count(*) FROM pg_index WHERE indrelid=target AND indisunique) <> 1
 THEN RAISE EXCEPTION 'incompatible billing admission table'; END IF;
END $verify$;
COMMIT;
"""


def migrate(identifier):
    from trio_fleet import Fleet

    require(os.geteuid() == 0 and trusted(ROOT / "host").read_text().strip() == "vps", "wrong coordinator")
    journal = Journal(ROOT)
    with journal.lock():
        state = journal.read()
        item = approved(identifier)
        require(item["mandatory"] is True and item["jobs"]["worker"] == item["sha"]
                and state["frozen"] and key(state["live"]) == state["rollback_verified"]
                and state["live"]["sha"] in item["compatible"]
                and not any(state.get(k) for k in ("pending", "running", "trial", "behind", "retired",
                                                   "interrupted", "offline", "auto_aux")), "unsafe rollout")
        fleet = Fleet()
        with fleet.locks(("vps",)):
            fleet.guard(item, latest=True)
            proof = state["snapshot_intents"][identifier]
            receipt = state["snapshot_receipts"][proof["nonce"]]
            require(receipt["drill"] is False and receipt["sha256"] == state["snapshots"][item["sha"]]
                    and 0 <= time.time() - receipt["created"] < 300
                    and trio_snapshot.confirm(item, proof, receipt), "fresh verified snapshot required")
            trio_jobs.verify(state["live"])
            trio_jobs.query("new_api", EXPAND)
            require(trio_jobs.query("new_api", "SELECT to_regclass('public.billing_request_claims') IS NOT NULL;") == "t",
                    "unconfirmed admission schema")
            journal.write(state, "billing admission schema verified " + item["sha"] + " " + receipt["sha256"])


if __name__ == "__main__":
    require(len(sys.argv) == 2, "approved manifest ID required")
    migrate(sys.argv[1])
