"""One-time import on vps after xingzhi-release snapshot. Never transport the source files."""
import json
import sys
import time

from controller import Journal, require
from trio_jobs import MARK, check_worker_config, env_of, identity, inspect, postgres, private_json, query
from trio_manifest import ROOT, approved, trusted


def migration_sql(config):
    # COPY data is separate from statement text. Do not include credential pairs.
    body = json.dumps(config, separators=(",", ":"), ensure_ascii=False).replace("\\", "\\\\")
    return r"""
BEGIN;
SET LOCAL lock_timeout = '3s';
SET LOCAL statement_timeout = '8s';
SET LOCAL ROLE new_api;
CREATE TABLE IF NOT EXISTS runtime_revisions (
 revision bigint PRIMARY KEY, actor bigint NOT NULL, created_at bigint NOT NULL, body text NOT NULL);
LOCK TABLE runtime_revisions IN SHARE ROW EXCLUSIVE MODE;
CREATE TEMP TABLE incoming_runtime(body text NOT NULL) ON COMMIT DROP;
COPY incoming_runtime FROM STDIN;
""" + body + r"""
\.
DO $$
DECLARE cfg jsonb := (SELECT body::jsonb FROM incoming_runtime);
BEGIN
 IF EXISTS (SELECT FROM runtime_revisions) THEN
   IF NOT EXISTS (SELECT FROM runtime_revisions WHERE revision=1 AND actor=0 AND body::jsonb=cfg)
      OR EXISTS (SELECT FROM runtime_revisions WHERE revision<>1) THEN
     RAISE EXCEPTION 'runtime already managed';
   END IF;
   RETURN;
 END IF;
 IF EXISTS (
   SELECT FROM inventory_platforms p WHERE mode='live' AND
   NOT COALESCE((cfg->'Sources'->p.origin->>'Channel')::bigint=p.source AND
       cfg->'Sources'->p.origin->>'Mode'='live' AND
       concat_ws('/',cfg->'Sources'->p.origin->>'Account',cfg->'Sources'->p.origin->>'Unit')=p.epoch,false)
 ) OR EXISTS (
   SELECT FROM jsonb_each(cfg->'Sources') s LEFT JOIN channels c ON c.id=(s.value->>'Channel')::bigint
   WHERE c.status IS DISTINCT FROM 1
 ) THEN RAISE EXCEPTION 'inventory binding changed'; END IF;
 INSERT INTO runtime_revisions SELECT 1,0,extract(epoch from now())::bigint,body FROM incoming_runtime;
END $$;
COMMIT;
"""


def migrate(identifier):
    journal = Journal(ROOT)
    with journal.lock():
        state = journal.read()
        item = approved(identifier)
        require(trusted(ROOT / "host").read_text().strip() == "vps" and item["mandatory"]
                and item["jobs"]["worker"] == item["sha"] and state["frozen"]
                and not any(state[k] for k in ("pending", "running", "trial", "behind", "retired")),
                "requires idle frozen coordinator")
        proof = state["snapshot_intents"][identifier]
        receipt = state["snapshot_receipts"][proof["nonce"]]
        require(receipt["release"] == identifier and receipt["proof"] == proof and not receipt["drill"]
                and receipt["sha256"] == state["snapshots"][item["sha"]]
                and 0 <= time.time() - receipt["created"] <= 300, "fresh approved snapshot required")
        postgres(True)
        worker = inspect(identity(MARK))
        status = worker["State"]
        require(status["Running"] and status["Health"]["Status"] == "healthy", "worker unavailable")
        check_worker_config(env_of(worker), status)
        sources = private_json(status, "inventory-sources.json")
        require(all(set(v) <= {"Channel", "Account", "Unit", "Mode", "MinSeconds", "Name"}
                    for v in sources.values()), "unexpected inventory fields")
        config = dict(Commerce=True, Inventory=True, Sources=sources)
        for key, name in (("InventoryTopic", "inventory"), ("TextTopic", "text")):
            topic = private_json(status, name + "-alert.json.topic", startup=True)
            config[key] = {k: topic[k] for k in ("chat_id", "message_thread_id")}
        query("new_api", migration_sql(config))
        saved = query("new_api", "SELECT body FROM runtime_revisions WHERE revision=1;")
        require(json.loads(saved) == config, "runtime import verification failed")
        print("verified revision 1, sources:", len(sources))


if __name__ == "__main__":
    migrate(sys.argv[1])
