"""Release-pinned application configuration. Only vps may open the central vault."""
import argparse
from datetime import datetime
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import resource
import sys
import tempfile
import time
import zlib

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from controller import Journal, require
from trio_manifest import HOSTS, MAIN, ROOT, approved, key, trusted

SG, OLD = MAIN
PIN = "STARLACE_CATALOG_SHA256"
MOUNT = "/run/starlace-email"
MEMORY = Path("/run/xingzhi-catalog")
SEALED = ROOT / "credentials"
SECRETS = set("""SESSION_SECRET CRYPTO_SECRET SQL_DSN REDIS_CONN_STRING FDE_REPORT_DSN
FDE_STRIPE_SECRET_KEY FDE_STRIPE_WEBHOOK_SECRET IMAGE_R2_ACCESS_KEY IMAGE_R2_ACCOUNT
IMAGE_R2_SECRET_KEY YUNQU_PRICING_TOKEN""".split())
SETTINGS = set("""EMAIL_AUTH_FROM EMAIL_AUTH_BREVO_FROM TEXT_BILLING_INDEPENDENT_CHAT_MODELS
TEXT_BILLING_INDEPENDENT_MODELS TEXT_BILLING_NATIVE_MODELS YUNQU_PRICING_GROUP
YUNQU_PRICING_CHANNEL_ID FDE_MAX_TOPUP_CNY FDE_STRIPE_LIVE ORDINARY_REFERRALS_ENABLED TEXT_ALERT_ENABLED""".split())
PROVIDERS = {"github", "oidc", "microsoft", "telegram-login"}
MAIL = {"resend-key", "brevo-key"} | {k + ".client" for k in PROVIDERS}
ALERTS = {"inventory-alert.json", "text-alert.json"}
READER_SETTINGS = {"SIXONER_API_KEY_ID", "SIXONER_USAGE_FROM", "SIXONER_USAGE_MODE"}
READER_SECRETS = {"SQL_DSN", "REDIS_CONN_STRING", "CRYPTO_SECRET"}
READER_KEY = "sixoner-read-key"
FILES = {"routes.json", "purchase.json", "extra-input.json", "procurement.json", "upstream-history.json"}


def encode(data):
    return json.dumps(data, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()


def digest(data):
    return hashlib.sha256(data).hexdigest()


def check_pin(pin):
    require(isinstance(pin, str) and re.fullmatch("[a-f0-9]{64}", pin), "invalid configuration pin")


def directory(pin, role):
    check_pin(pin)
    require(role in ("web", "worker", "reader"), "invalid deployment role")
    return MEMORY / (role + "-" + pin)


def crypt(label, data, encrypt):
    from trio_stage import run
    args = ["systemd-creds", "--name=" + label]
    args += ["--with-key=host", "encrypt"] if encrypt else ["decrypt"]
    return run(*args, "-", "-", data=data).encode()


def check_catalog(catalog):
    if "change" in catalog:
        require(re.fullmatch("[a-zA-Z0-9]{20,64}",catalog["change"]), "bad change identifier")
    if "sixoner" in catalog:
        cfg = catalog["sixoner"]
        require(
            set(cfg) == READER_SETTINGS
            and cfg["SIXONER_USAGE_MODE"] == "apply"
            and re.fullmatch("[0-9]+", cfg["SIXONER_API_KEY_ID"])
            and 0 < int(cfg["SIXONER_API_KEY_ID"]) < 2**63,
            "invalid reader binding",
        )
        since = datetime.fromisoformat(cfg["SIXONER_USAGE_FROM"].replace("Z", "+00:00"))
        require(since.tzinfo and 0 < since.timestamp() <= time.time(), "invalid reader start")
        rules = json.loads(catalog["files"]["procurement.json"])
        for channel in ("26", "48"):
            require(
                rules[channel]["origin"] == "https://sixoner.ai" and rules[channel]["unit"] == 1,
                "unsupported Sixoner procurement",
            )
    require(
        set(catalog) - {"change", "sixoner"} == {"files", "settings", "open", "version", "ses_hosts", "ledger"}
        and re.fullmatch("ledger-[a-z0-9-]+", catalog["ledger"])
        and set(catalog["files"]) == FILES
        and set(catalog["settings"]) == SETTINGS
        and set(catalog["open"]) <= PROVIDERS | {"registration"}
        and set(catalog["ses_hosts"]) <= set(HOSTS)
        and re.fullmatch("[a-f0-9]{40}", catalog["version"]),
        "invalid catalog structure",
    )
    for name, raw in catalog["files"].items():
        values = json.loads(raw)
        require(isinstance(values, dict) and values and all(
            k.strip() and isinstance(v, str if name == "purchase.json" else dict)
            for k, v in values.items()), "invalid catalog entries")
    files = catalog["files"]
    prices = {k: digest(files[k].encode()) for k in ("procurement.json", "purchase.json")}
    return dict(catalog_sha256=digest(encode(catalog)), billing_sha256=digest(encode(prices)),
                routes_sha256=digest(files["routes.json"].encode()))


def capture(version):
    import trio_stage as stage
    import trio_jobs as jobs
    web = stage.source(OLD)
    env = stage.env_of(web)
    worker = jobs.inspect(jobs.identity(jobs.MARK))
    state = worker["State"]
    require(state["Running"] and state["Health"]["Status"] == "healthy" and PIN not in env,
            "initial import requires a healthy legacy generation")
    worker_env = stage.env_of(worker)
    require(all(env[k] == worker_env[k] for k in SECRETS | SETTINGS), "worker settings differ")
    root = Path("/proc", str(web["State"]["Pid"]), "root")
    ledger = root / env["TEXT_BILLING_SHADOW_DIR"].lstrip("/")
    files = {k: (ledger / k).read_text() for k in FILES - {"routes.json"}}
    files["routes.json"] = (root / env["TEXT_ROUTE_CATALOG"].lstrip("/")).read_text()
    flags = []
    for name in sorted(PROVIDERS | {"registration"}):
        path = stage.MAIL[OLD] / (name + ".open")
        if path.exists():
            require((root / MOUNT.lstrip("/") / path.name).samefile(path), "stale login switch")
            flags.append(name)
    require(flags, "missing login switches")
    catalog = dict(files=files, settings={k: env[k] for k in SETTINGS}, version=version, ledger=ledger.name,
                   open=flags, ses_hosts=sorted(set(HOSTS) - {SG}))
    vault = dict(env={k: env[k] for k in SECRETS}, mail={}, worker={})
    for k in MAIL | {"ses.json", "maintenance.json"} | ALERTS:
        raw = stage.mounted_config(OLD, state, MOUNT + "/" + k).decode()
        if k in ALERTS:
            raw = encode([json.loads(raw)[0], "managed"]).decode()
        vault["worker" if k in ALERTS or k == "maintenance.json" else "mail"][k] = raw
    return catalog, vault


def roles(host, catalog=None):
    require(host in HOSTS, "unknown role recipient")
    if host == OLD and catalog and "sixoner" in catalog:
        return ("web", "worker", "reader")
    return ("web", "worker") if host in MAIN else ("web",)


def render(catalog, vault, host, role):
    require(role in roles(host, catalog), "invalid recipient")
    require(set(vault["env"]) == SECRETS and set(vault["mail"]) == MAIL | {"ses.json"}
            and set(vault["worker"]) == ALERTS | {"maintenance.json"}, "invalid secret inventory")
    if role == "reader":
        env = {k: vault["env"][k] for k in READER_SECRETS}
        env.update(catalog["sixoner"], TEXT_ALERT_ENABLED=catalog["settings"]["TEXT_ALERT_ENABLED"])
        return {
            READER_KEY: vault["reader"][READER_KEY],
            "environment.json": encode(env).decode(),
            "catalog.json": encode(catalog).decode(),
        }
    env = vault["env"] | catalog["settings"]
    if host == SG:
        for k in ("SQL_DSN", "REDIS_CONN_STRING", "FDE_REPORT_DSN"):
            require(env[k].count("@10.79.43.1:") == 1, "unexpected relay address")
            env[k] = env[k].replace("@10.79.43.1:", "@172.31.44.33:")
    values = {k: vault["mail"][k] for k in MAIL}
    if host in catalog["ses_hosts"]:
        values["ses.json"] = vault["mail"]["ses.json"]
    if role == "worker":
        values.update(vault["worker"])
    if "console" in vault:
        values["storage.key"] = vault["storage"]
        if role == "web":
            values["console.key"] = vault["console"]
    values.update({k + ".open": "" for k in catalog["open"]})
    values["environment.json"] = encode(env).decode()
    values["catalog.json"] = encode(catalog).decode()
    return values


def validate_role(host, role, pin, values):
    from trio_stage import endpoints

    catalog = json.loads(values["catalog.json"])
    require(check_catalog(catalog)["catalog_sha256"] == pin, "catalog changed")
    require(role in roles(host, catalog), "unexpected role")
    if role == "reader":
        env = json.loads(values["environment.json"])
        require(
            set(values) == {READER_KEY, "environment.json", "catalog.json"}
            and re.fullmatch(r"uak_[^\s\x00]+", values[READER_KEY])
            and len(values[READER_KEY].encode()) <= 4096
            and set(env) == READER_SETTINGS | READER_SECRETS | {"TEXT_ALERT_ENABLED"}
            and all(env[k] == v for k, v in catalog["sixoner"].items())
            and env["TEXT_ALERT_ENABLED"] == catalog["settings"]["TEXT_ALERT_ENABLED"]
            and all(isinstance(v, str) and v and not any(c in v for c in "\0\r\n") for v in env.values()),
            "invalid isolated reader configuration",
        )
        return catalog
    expected = MAIL | {"environment.json", "catalog.json"} | {k + ".open" for k in catalog["open"]}
    if "storage.key" in values:
        require(values["storage.key"], "empty storage key")
        expected.add("storage.key")
        if role == "web":
            require(re.fullmatch("[a-f0-9]{64}",values["console.key"]), "missing console key")
            expected.add("console.key")
    if host in catalog["ses_hosts"]:
        expected.add("ses.json")
        ses = json.loads(values["ses.json"])
        require(ses["access_key_id"] and ses["secret_access_key"] and ses["from"], "invalid SES settings")
    if role == "worker":
        expected.update(ALERTS | {"maintenance.json"})
        require(json.loads(values["maintenance.json"])["to"], "missing mail maintenance recipient")
        for k in ALERTS:
            token, _ = json.loads(values[k])
            require(re.fullmatch(r"[0-9]+:[A-Za-z0-9_-]+", token), "invalid alert credential")
    require(set(values) == expected and all(isinstance(x, str) for x in values.values()), "unexpected role files")
    for k in MAIL:
        parts = values[k].strip().split()
        require(len(parts) == (2 if k.endswith(".client") else 1), "invalid mail or login credential")
    env = json.loads(values["environment.json"])
    require(set(env) == SECRETS | SETTINGS and all(isinstance(v, str) and v and not any(
        c in v for c in "\0\r\n") for v in env.values())
        and all(env[k] == v for k, v in catalog["settings"].items()), "invalid role environment")
    list(endpoints(host, env))
    return catalog


def persist(path, raw):
    from trio_stage import sync_dir
    path.parent.mkdir(mode=0o700, exist_ok=True, parents=True)
    trusted(path.parent, directory=True)
    if not path.exists():
        with tempfile.NamedTemporaryFile(dir=path.parent) as tmp:
            tmp.write(raw)
            tmp.flush()
            os.fsync(tmp.fileno())
            os.link(tmp.name, path)
        sync_dir(path.parent)
    require(trusted(path).read_bytes() == raw, "immutable deployment file differs")


def materialize(host, role, pin, values):
    dest = directory(pin, role)
    validate_role(host, role, pin, values)
    for name, value in values.items():
        persist(dest / name, value.encode())
    require({p.name for p in dest.iterdir()} == set(values), "unexpected credential file")


def install(host, item, role, payload):
    from trio_stage import DATA, MASK, run
    pin = item["catalog_sha256"]
    raw = zlib.decompress(base64.b64decode(payload, validate=True))
    values = json.loads(raw)
    catalog = validate_role(host, role, pin, values)
    require(all(item[k] == v for k, v in check_catalog(catalog).items()), "wrong release catalog")
    require(run("findmnt", "-no", "FSTYPE", "/run") == "tmpfs", "volatile mount required")
    label = directory(pin, role).name
    path = SEALED / label
    if not path.exists():
        persist(path, crypt(label, raw, True))
    require(crypt(label, trusted(path).read_bytes(), False) == raw, "credential seal mismatch")
    materialize(host, role, pin, values)
    files = catalog["files"]
    for k in ("purchase.json", "procurement.json"):
        persist(ROOT / "billing" / item["billing_sha256"] / k, files[k].encode())
    if role == "web":
        DATA[host].mkdir(mode=0o700, exist_ok=True)
        ledger = trusted(DATA[host], directory=True) / catalog["ledger"]
        persist(ledger / ("routes-" + item["routes_sha256"] + ".json"), files["routes.json"].encode())
        if host == HOSTS[-1] and not MASK.exists():
            persist(MASK, b"")
    return True


def restore():
    host = trusted(ROOT / "host").read_text().strip()
    from trio_stage import run
    require(run("findmnt", "-no", "FSTYPE", "/run") == "tmpfs", "volatile mount required")
    if not SEALED.exists():
        return
    for file in trusted(SEALED, directory=True).iterdir():
        if not re.fullmatch("(web|worker|reader)-[0-9a-f]{64}", file.name):
            continue
        role, pin = file.name.split("-")
        values = json.loads(crypt(file.name, trusted(file).read_bytes(), False))
        materialize(host, role, pin, values)


def environment(pin, role):
    path = directory(pin, role)
    return json.loads(trusted(path / "environment.json").read_bytes())


def verify_mount(info, pin, role):
    path = directory(pin, role)
    host = trusted(ROOT / "host").read_text().strip()
    values = {p.name: trusted(p).read_text() for p in trusted(path, directory=True).iterdir()}
    validate_role(host, role, pin, values)
    sealed = trusted(SEALED / path.name).read_bytes()
    require(crypt(path.name, sealed, False) == encode(values), "role credentials changed")
    if info["State"]["Running"]:
        mount = Path("/proc", str(info["State"]["Pid"]), "root/run/starlace-email")
        require(mount.samefile(path), "stale configuration mount")
    return path


def migration_sql(pin, catalog, sealed):
    check_pin(pin)
    require(digest(encode(catalog)) == pin, "wrong catalog digest")
    # No secret or configuration literal in SQL text. COPY receives encoded
    # data on stdin. Only the coordinator can read the encrypted vault.
    row = "\t".join((pin, base64.b64encode(encode(catalog)).decode(), base64.b64encode(sealed).decode()))
    return r"""
BEGIN;
SET LOCAL lock_timeout='3s';
SET LOCAL statement_timeout='8s';
CREATE SCHEMA IF NOT EXISTS starlace_config;
REVOKE ALL ON SCHEMA starlace_config FROM PUBLIC, new_api;
GRANT USAGE ON SCHEMA starlace_config TO new_api;
CREATE TABLE IF NOT EXISTS starlace_config.catalogs (
 digest text PRIMARY KEY, body text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 CHECK (digest = encode(sha256(convert_to(body,'UTF8')),'hex')));
CREATE TABLE IF NOT EXISTS starlace_config.vault (
 digest text PRIMARY KEY REFERENCES starlace_config.catalogs(digest), envelope text NOT NULL);
REVOKE ALL ON starlace_config.catalogs,starlace_config.vault FROM PUBLIC,new_api;
GRANT SELECT ON starlace_config.catalogs TO new_api;
CREATE TABLE IF NOT EXISTS starlace_config.commands (
 id text PRIMARY KEY CHECK (id ~ '^[a-zA-Z0-9]{20,64}$'), actor bigint NOT NULL CHECK(actor>0),
 base text NOT NULL REFERENCES starlace_config.catalogs(digest),
 action text NOT NULL CHECK(action IN ('replace','reveal')),
 field text NOT NULL CHECK(field ~ '^[a-zA-Z0-9_.-]{1,70}$'),
 envelope text NOT NULL CHECK(length(envelope)<=360000),
 status text NOT NULL DEFAULT 'pending', target text NOT NULL DEFAULT '',
 answer text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT clock_timestamp());
CREATE UNIQUE INDEX IF NOT EXISTS one_change ON starlace_config.commands((1))
 WHERE action='replace' AND status IN ('pending','preparing','syncing');
CREATE INDEX IF NOT EXISTS command_history ON starlace_config.commands(created_at DESC);
REVOKE ALL ON starlace_config.commands FROM PUBLIC,new_api;
GRANT INSERT(id,actor,base,action,field,envelope),SELECT(id,actor,base,action,field,status,target,answer,created_at)
 ON starlace_config.commands TO new_api;
CREATE TEMP TABLE incoming(digest text, body text, envelope text) ON COMMIT DROP;
COPY incoming FROM stdin;
""" + row + r"""
\.
INSERT INTO starlace_config.catalogs(digest,body)
 SELECT digest,convert_from(decode(body,'base64'),'UTF8') FROM incoming ON CONFLICT DO NOTHING;
INSERT INTO starlace_config.vault SELECT digest,envelope FROM incoming ON CONFLICT DO NOTHING;
DO $$
BEGIN
 IF has_table_privilege('new_api','starlace_config.vault','SELECT')
 OR has_table_privilege('new_api','starlace_config.catalogs','UPDATE,INSERT,DELETE')
 THEN RAISE EXCEPTION 'unexpected catalog grants'; END IF;
END $$;
COMMIT;
"""


def load(pin):
    from trio_jobs import query
    check_pin(pin)
    row = query("new_api", "SELECT json_build_array(c.body,v.envelope) FROM starlace_config.catalogs c "
                "JOIN starlace_config.vault v USING(digest) WHERE c.digest='" + pin + "';")
    body, cipher = json.loads(row)
    require(digest(body.encode()) == pin, "catalog integrity check failed")
    return json.loads(body), json.loads(crypt("vault-" + pin, base64.b64decode(cipher), False))


def publish(item, catalog, vault, state, *, automatic=False, nodes=None):
    from trio_jobs import postgres, query
    identifier = key(item)
    proof = state["snapshot_intents"][identifier]
    receipt = state["snapshot_receipts"][proof["nonce"]]
    require(item["mandatory"] and item["jobs"]["worker"] == item["sha"] and not state["behind"]
            and (state["frozen"] if not automatic else item["config_parent"] == key(state["live"]))
            and receipt["release"] == identifier and receipt["proof"] == proof and not receipt["drill"]
            and receipt["sha256"] == state["snapshots"][item["sha"]]
            and 0 <= time.time() - receipt["created"] <= 300, "fresh approved snapshot required")
    require(all(item[k] == v for k, v in check_catalog(catalog).items()), "unapproved settings")
    if "sixoner" in catalog:
        require(item["jobs"]["reader"] == item["sha"], "reader must follow release")
        validate_role(OLD, "reader", item["catalog_sha256"], render(catalog, vault, OLD, "reader"))
    if nodes is None:
        postgres(True)
    pin = item["catalog_sha256"]
    if "console" not in vault:
        bootstrap = ROOT / "console-bootstrap"
        if not bootstrap.exists():
            persist(bootstrap,crypt("console-bootstrap",os.urandom(32).hex().encode(),True))
        vault.update(console=crypt("console-bootstrap",trusted(bootstrap).read_bytes(),False).decode(),
                     storage=vault["env"]["CRYPTO_SECRET"])
    sealed = crypt("vault-" + pin, encode(vault), True)
    require(json.loads(crypt("vault-" + pin, sealed, False)) == vault, "vault validation failed")
    if nodes is None:
        query("new_api", migration_sql(pin, catalog, sealed))
    else:
        from trio_console import write
        write(nodes, action="publish", release=identifier, sealed=base64.b64encode(sealed).decode())
    require(load(pin) == (catalog, vault), "existing immutable revision differs")


def candidate(version, update):
    if update is None:
        return capture(version)
    # Accept a private operator-supplied patch only on the controller.
    patch = json.loads(trusted(update).read_bytes())
    catalog, vault = load(patch.pop("base"))
    if patch.pop("import_reader", False):
        import trio_jobs as jobs
        from controller import Journal

        live = Journal(ROOT).read()["live"]
        require(
            "reader" not in vault
            and "sixoner" not in catalog
            and live["catalog_sha256"] == digest(encode(catalog)),
            "reader already managed or stale",
        )
        build = jobs.releases(live)[live["jobs"]["reader"]]
        d = jobs.inspect("xingzhi-sixoner-" + build["sha"][:8])
        jobs.healthy(d, build, reader=True)
        env = jobs.env_of(d)
        require(all(env[k] == vault["env"][k] for k in READER_SECRETS), "reader connection drift")
        root = Path("/proc", str(d["State"]["Pid"]), "root")
        old = json.loads((root / "run/accounting/procurement.json").read_bytes())
        new = json.loads(catalog["files"]["procurement.json"])
        require(all(old[k] == new[k] for k in ("26", "48")), "reader procurement drift")
        file = root / "run/sixoner/read-key"
        require(
            file.is_file()
            and not file.is_symlink()
            and not file.stat().st_mode & 0o077
            and file.stat().st_size <= 4096,
            "invalid reader key source",
        )
        vault["reader"] = {READER_KEY: file.read_text().strip()}
        catalog["sixoner"] = {k: env[k] for k in READER_SETTINGS}
    require(set(patch) <= {"files", "settings", "open", "ses_hosts", "env", "mail", "worker"},
            "unknown update fields")
    for field in ("open", "ses_hosts"):
        if field in patch:
            catalog[field] = sorted(patch[field])
    for field in ("files", "settings"):
        catalog[field].update(patch.get(field, {}))
    for field in ("env", "mail", "worker"):
        vault[field].update(patch.get(field, {}))
    catalog["version"] = version
    return catalog, vault


def main():
    from trio_fleet import Fleet
    os.umask(0o077)
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["restore", "plan", "publish", "provision"])
    parser.add_argument("identifier", nargs="?")
    parser.add_argument("--update", type=Path)
    args = parser.parse_args()
    require(os.geteuid() == 0, "root required")
    if args.action == "restore":
        return restore()
    require(trusted(ROOT / "host").read_text().strip() == OLD, "only coordinator may distribute")
    journal = Journal(ROOT)
    fleet = Fleet()
    with journal.lock():
        state = journal.read()
        require(not any(state.get(k) for k in ("pending", "running", "trial", "retired", "behind")),
                "idle queue required")
        if args.action == "plan":
            with fleet.locks([OLD]):
                catalog, vault = candidate(args.identifier, args.update)
                pins = check_catalog(catalog)
                for host in HOSTS:
                    validate_role(host, "web", pins["catalog_sha256"], render(catalog, vault, host, "web"))
                if "sixoner" in catalog:
                    validate_role(
                        OLD,
                        "reader",
                        check_catalog(catalog)["catalog_sha256"],
                        render(catalog, vault, OLD, "reader"),
                    )
                for candidate_host in MAIN:
                    validate_role(candidate_host, "worker", pins["catalog_sha256"], render(catalog, vault, candidate_host, "worker"))
                print(json.dumps(pins))
                return
        item = approved(args.identifier)
        fleet.guard(item, latest=args.action == "publish")
        with fleet.locks(HOSTS) as peers:
            for peer in peers.values():
                require(peer.call("catalog_approval", id=args.identifier) is True, "missing approval")
            if args.action == "publish":
                catalog, vault = candidate(item["sha"], args.update)
                for host in HOSTS:
                    validate_role(host, "web", item["catalog_sha256"], render(catalog, vault, host, "web"))
                if "sixoner" in catalog:
                    validate_role(
                        OLD,
                        "reader",
                        check_catalog(catalog)["catalog_sha256"],
                        render(catalog, vault, OLD, "reader"),
                    )
                for candidate_host in MAIN:
                    validate_role(candidate_host, "worker", item["catalog_sha256"], render(catalog, vault, candidate_host, "worker"))
                publish(item, catalog, vault, state)
            catalog, vault = load(item["catalog_sha256"])
            for host, peer in peers.items():
                for role in roles(host, catalog):
                    values = render(catalog, vault, host, role)
                    payload = base64.b64encode(zlib.compress(encode(values))).decode()
                    require(len(payload) < 64000, "role package too large")
                    require(peer.call("catalog_install", id=args.identifier, role=role, payload=payload)
                            is True, "failed to install configuration")
                    print(host, role, "verified")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        import traceback
        frame = traceback.extract_tb(exc.__traceback__)[-1]
        print("catalog operation failed", type(exc).__name__, frame.name, frame.lineno, file=sys.stderr)
        sys.exit(1)
