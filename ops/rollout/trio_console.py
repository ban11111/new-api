"""Process one authenticated console request. Only the coordinator decrypts the vault."""

import base64
import json
import os
from pathlib import Path
import re
import resource
import secrets
import sys
import time
import zlib

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import require
from trio_manifest import MAIN, HOSTS, ROOT, approved, key, target, trusted
import trio_catalog as catalog
import trio_stage as stage

TABLE = "starlace_config.commands"


def prepare_node(host, req):
    """Only derive a configuration variant of the actual serving artifact."""
    base = approved(req["base"])
    current = stage.source(host)
    require(current["Config"]["Labels"][stage.GENERATION] == key(base), "stale configuration source")
    if req["op"] == "config_reserve":
        return stage.reserve(host, base["sha"], req["port"])
    item = req["item"]
    identifier = key(item)
    require(
        item["config_parent"] == key(base)
        and item["catalog_sha256"] != base["catalog_sha256"]
        and item["jobs"] == dict(base["jobs"], worker=base["sha"])
        and item["compatible"] == [base["sha"]]
        and all(item[k] == base[k] for k in ("sha", "digest", "image", "assets", "version")),
        "not a configuration-only release",
    )
    if req["op"] == "config_approve":
        with stage.reservations(host) as leases:
            lease = leases[item["ips"][host]]
            require(
                lease["source"] == current["Id"]
                and lease["port"] == item["ports"][host]
                and lease["sha"] == item["sha"],
                "invalid configuration lease",
            )
        catalog.persist(ROOT / "approved" / identifier, catalog.encode(item))
        return approved(identifier) == item
    require(req["op"] == "config_create", "invalid operation")
    return stage.create(host, target(item, host))


def protected(vault, field):
    for group in ("env", "mail", "worker", "reader"):
        if field in vault.get(group, {}):
            return vault[group]
    raise ValueError("unknown protected field")


def change(public, vault, field, value):
    require(isinstance(value, str) and value.strip() and "\0" not in value, "missing value")
    if field in catalog.FILES:
        public["files"][field] = value
    elif field == "Sixoner":
        require("sixoner" in public, "unmanaged reader")
        public["sixoner"] = json.loads(value)
    elif field in ("settings", "open", "ses_hosts"):
        data = json.loads(value)
        if field == "settings":
            require(
                isinstance(data, dict)
                and set(data) == catalog.SETTINGS
                and all(
                    data[k] in ("true", "false")
                    for k in ("FDE_STRIPE_LIVE", "ORDINARY_REFERRALS_ENABLED", "TEXT_ALERT_ENABLED")
                )
                and int(data["FDE_MAX_TOPUP_CNY"]) > 0
                and int(data["YUNQU_PRICING_CHANNEL_ID"]) > 0,
                "invalid settings",
            )
        else:
            require(isinstance(data, list) and len(set(data)) == len(data), "invalid switches")
        public[field] = data
    else:
        group = protected(vault, field)
        if field.endswith(".client"):
            client, secret = value.strip().split()
            value = client + "\n" + secret
        if field in catalog.ALERTS:
            value = catalog.encode([value.strip(), "managed"]).decode()
        if field in ("SESSION_SECRET", "CRYPTO_SECRET"):
            require(len(value) >= 32 and len(set(value)) >= 10, "weak secret")
        if field in ("SQL_DSN", "FDE_REPORT_DSN", "REDIS_CONN_STRING"):
            from urllib.parse import urlsplit

            # Only credentials can change. No redirects to an arbitrary service.
            before, after = urlsplit(group[field]), urlsplit(value)
            require(
                before._replace(netloc=before.netloc.rsplit("@", 1)[-1])
                == after._replace(netloc=after.netloc.rsplit("@", 1)[-1]),
                "endpoint drift",
            )
        if field == "FDE_STRIPE_WEBHOOK_SECRET":
            require(value.startswith("whsec_"), "invalid webhook credential")
        if field == "FDE_STRIPE_SECRET_KEY":
            require(value.startswith(("sk_live_", "rk_live_", "sk_test_", "rk_test_")), "invalid stripe key")
        group[field] = value


def package(public, vault, host, role, pin):
    values = catalog.render(public, vault, host, role)
    catalog.validate_role(host, role, pin, values)
    payload = base64.b64encode(zlib.compress(catalog.encode(values))).decode()
    require(len(payload) < 64000, "oversized configuration")
    return payload


def queue(ctl, row, public, vault):
    from trio_release import migration_snapshot
    import trio_jobs

    paired = os.path.lexists("/etc/xz-ha/worker.json")
    if paired:
        require(ctl and ctl.state.get("ha_checkpoint"), "guarded Worker needs paired staging")
    base = ctl.state["live"]
    parent = key(base)
    public.update(change=row["id"], version=base["sha"])
    pins = catalog.check_catalog(public)
    payloads = {
        (h, r): package(public, vault, h, r, pins["catalog_sha256"])
        for h in HOSTS
        for r in catalog.roles(h, public)
    }
    ctl.authorize(base, latest=True)
    with ctl.fleet.locks(HOSTS) as nodes:
        ctl.verify(base, nodes)
        used = set()
        for p in trusted(ROOT / "approved", directory=True).iterdir():
            if re.fullmatch("[0-9a-f]{64}", p.name):
                used.update(approved(p.name)["ports"].values())
        ports = dict(zip(HOSTS, secrets.SystemRandom().sample(sorted(set(range(20000, 30000)) - used), 3)))
        ips = {h: n.call("config_reserve", base=parent, port=ports[h]) for h, n in nodes.items()}
        item = dict(
            base,
            config_parent=parent,
            mandatory=True,
            compatible=[base["sha"]],
            jobs=dict(base["jobs"], worker=base["sha"]),
            ports=ports,
            ips=ips,
            containers={h: f"xingzhi-release-{ports[h]}" for h in HOSTS},
            **pins,
        )
        identifier = key(item)
        for peer in nodes.values():
            require(peer.call("config_approve", base=parent, item=item) is True, "unconfirmed approval")
        ctl.authorize(item, latest=True)
        migration_snapshot(ctl, item, nodes)
        if not paired:
            catalog.publish(item, public, vault, ctl.state, automatic=True)
        for (h, r), payload in payloads.items():
            require(
                nodes[h].call("catalog_install", id=identifier, role=r, payload=payload) is True,
                "installation failed",
            )
        if paired:
            catalog.publish(item, public, vault, ctl.state, automatic=True, nodes=nodes)
        for peer in nodes.values():
            require(peer.call("config_create", base=parent, item=item), "missing archive")
        if paired:
            import trio_handoff
            trio_handoff.prepare(ctl, nodes, base, item, True)
        else:
            trio_jobs.stage(item)
            require(trio_jobs.preflight(base, item), "worker unavailable")
        update(row, "syncing", pins["catalog_sha256"], nodes=nodes)
        ctl.enqueue(item)


def sql(statement):
    from trio_jobs import query

    return query("new_api", statement)


def writer_command(node, req):
    """Only fixed operations, never accept SQL or a vault decryption key."""
    from trio_jobs import query, guarded_lock
    require(node in MAIN and stage.database_writer(node) == node, "not the current writer")
    if req["action"] == "publish":
        item = approved(req["release"])
        require("config_parent" in item and item["mandatory"], "unapproved configuration")
        pin = item["catalog_sha256"]
        public = json.loads(trusted(catalog.directory(pin, "web") / "catalog.json").read_bytes())
        require(all(item[k] == v for k, v in catalog.check_catalog(public).items()), "catalog changed")
        guarded_lock(node, True)
        guarded_lock(node, True, slot=2)
        query("new_api", catalog.migration_sql(pin, public, base64.b64decode(req["sealed"], validate=True)), node=node)
    else:
        statement = receipt_sql(req)
        require(query("new_api", statement, node=node) == "1", "request expired or already consumed")
    require(stage.database_writer(node) == node, "writer changed")
    return True


def write(nodes, **payload):
    from trio_fleet import Fleet
    writer = stage.database_writer(catalog.OLD)
    if writer == catalog.OLD:
        return writer_command(writer, payload)
    if nodes is None:
        with Fleet().locks([writer]) as locked:
            require(locked[writer].call("console_write", **payload) is True, "unconfirmed write")
    else:
        require(nodes[writer].call("console_write", **payload) is True, "unconfirmed write")


def receipt_sql(req):
    if req["action"] == "expire":
        return f"WITH expired AS (UPDATE {TABLE} SET answer='' WHERE answer<>'' AND created_at < now()-interval '20 seconds') SELECT 1;"
    status, target, answer = req["status"], req["target"], req["answer"]
    before = req["before"]
    require(req["action"] == "receipt" and re.fullmatch("[A-Za-z0-9]{20,64}", req["id"])
            and before in ("pending", "preparing", "syncing")
            and (status == "failed" or (before, status) in
                 (("pending", "preparing"), ("pending", "revealed"), ("preparing", "syncing"), ("syncing", "applied")))
            and re.fullmatch("[0-9a-f]{64}|", target)
            and re.fullmatch("[a-zA-Z0-9+/=]*", answer), "invalid receipt")
    fresh = ""
    if before == "pending" and status != "failed":
        action, ttl = ("reveal", "12 seconds") if status == "revealed" else ("replace", "15 minutes")
        fresh = f""" AND action='{action}' AND created_at > clock_timestamp()-interval '{ttl}'
                     AND EXISTS (SELECT FROM public.users u WHERE u.id=actor AND u.role=100
                                 AND u.status=1 AND u.deleted_at IS NULL)"""
    return (f"UPDATE {TABLE} SET status='{status}',target='{target}',answer='{answer}',envelope='' "
            f"WHERE id='{req['id']}' AND status='{before}'{fresh} RETURNING 1;")


def update(row, status, target="", answer="", nodes=None):
    write(nodes, action="receipt", id=row["id"], before=row["status"], status=status,
          target=target, answer=answer)
    row["status"] = status


def process(ctl, row):
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM

    state = ctl.state
    pin = state["live"]["catalog_sha256"]
    if row["status"] == "syncing":
        if pin == row["target"]:
            update(row, "applied", pin)
        elif state["pending"] or state["running"]:
            return
        else:
            update(row, "failed")
        return
    if row["status"] == "preparing" or row["base"] != pin or not row["valid"]:
        update(row, "failed")
        return
    public, vault = catalog.load(pin)
    aad = "|".join(str(row[k]) for k in ("id", "actor", "base", "action", "field")).encode()
    raw = base64.b64decode(row["envelope"], validate=True)
    data = AESGCM(bytes.fromhex(vault["console"])).decrypt(raw[:12], raw[12:], aad)
    field = row["field"]
    if row["action"] == "reveal":
        value = protected(vault, field)[field]
        if field in catalog.ALERTS:
            value = json.loads(value)[0]
        nonce = os.urandom(12)
        answer = nonce + AESGCM(data[:32]).encrypt(nonce, value.encode(), aad)
        update(row, "revealed", answer=base64.b64encode(answer).decode())
        return
    require(row["action"] == "replace", "unknown action")
    if field.startswith("backup."):
        from trio_backup import authorize_command, append_backup
        append_backup(public, authorize_command(row, data[32:]))
    else:
        change(public, vault, field, data[32:].decode())
    update(row, "preparing")
    queue(ctl, row, public, vault)


def poll(ctl):
    # Read locally, then compare-and-set on the verified writer. The vault
    # and its decryptor stay on the coordinator even after a role change.
    if sql(f"SELECT EXISTS(SELECT FROM {TABLE} WHERE answer<>'' AND created_at < now()-interval '20 seconds')") == "t":
        write(None, action="expire")
    rows = sql(f"""
       SELECT row_to_json(c) FROM (
       SELECT id,actor,base,action,field,envelope,status,target,
        (created_at > now()-CASE WHEN action='reveal' THEN interval '12 seconds' ELSE interval '15 minutes' END
        AND EXISTS (SELECT FROM public.users u WHERE u.id=actor AND u.role=100 AND u.status=1 AND u.deleted_at IS NULL)) AS valid
       FROM {TABLE} WHERE status IN ('pending','preparing','syncing')
       ORDER BY (action='reveal') DESC,created_at LIMIT 1) c;""")
    if not rows:
        return
    row = json.loads(rows)
    with ctl.journal.lock():
        state = ctl.state = ctl.journal.read()
        if (
            row["action"] == "replace"
            and row["status"] == "pending"
            and row["valid"]
            and (
                any(
                    state.get(k)
                    for k in (
                        "trial",
                        "behind",
                        "retired",
                        "running",
                        "pending",
                        "interrupted",
                        "frozen",
                        "auto_aux",
                        "offline",
                    )
                )
                or state["rollback_verified"] != key(state["live"])
            )
        ):
            return
        try:
            process(ctl, row)
        except Exception as e:
            if not (ctl.journal.read().get("pending") or {}).get("catalog_sha256"):
                update(row, "failed")
            raise
        start = row["action"] == "replace" and row["status"] == "syncing" and state.get("pending")
    if start:
        stage.run("systemctl", "start", "--no-block", "xingzhi-release.service")


def main():
    import trio_jobs
    from trio_release import Controller, Fleet

    os.umask(0o077)
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    require(
        os.geteuid() == 0 and trusted(ROOT / "host").read_text().strip() == catalog.OLD, "coordinator required"
    )
    ctl = Controller(ROOT, Fleet(), trio_jobs)
    while True:
        try:
            poll(ctl)
        except Exception as e:
            import traceback

            frames = traceback.extract_tb(e.__traceback__)
            print(
                "configuration request failed",
                type(e).__name__,
                [(f.name, f.lineno) for f in frames[-3:]],
                flush=True,
            )
        time.sleep(2)


if __name__ == "__main__":
    main()
