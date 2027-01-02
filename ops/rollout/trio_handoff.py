"""Locked rotation between two approved, supervised Worker generations."""
import json
import os
import secrets
import tempfile
import time

from controller import require
import trio_catalog as catalog
import trio_jobs as jobs
import trio_pair as pair
import trio_stage as stage
import trio_worker as worker
from trio_manifest import MAIN, HOSTS, ROOT, approved, key, trusted


def changes(source, dest):
    return any(source.get(k) != dest.get(k) for k in
               ("jobs", "catalog_sha256", "billing_sha256", "routes_sha256"))


def compatible(source, dest):
    for item in (source, dest):
        require(item["mandatory"] and item["jobs"]["worker"] == item["jobs"]["reader"] == item["sha"]
                and item.get("catalog_sha256"), "paired deployment needs both jobs pinned")
    if source["sha"] == dest["sha"]:
        require(dest.get("config_parent") == key(source) or source.get("config_parent") == key(dest),
                "unrelated configuration generations")
    else:
        require(source["sha"] in dest["compatible"] or dest["sha"] in source["compatible"],
                "incompatible job transition")
    require(changes(source, dest), "no job transition")


def candidate(node, source, dest, session, create):
    receipt = json.loads(trusted(pair.RECEIPT).read_bytes())
    _, current, build = pair.recorded(node, session, receipt["live"])
    require(build == source and json.loads(trusted(worker.MARKER).read_bytes()) == current,
            "unexpected active Worker")
    catalog.persist(ROOT / "pairs" / key(source), catalog.encode(receipt))
    path = ROOT / "candidates" / key(dest)
    if not path.exists():
        previous = ROOT / "pairs" / key(dest)
        if previous.exists():
            cfg = json.loads(trusted(previous).read_bytes())["members"][node]
        else:
            require(create, "missing standby artifact")
            template = stage.container_env(stage.env_of(stage.inspect(current["id"])))
            require(set(template) == pair.FIELDS, "unexpected Worker template")
            template[catalog.PIN] = dest["catalog_sha256"]
            port = 20000 + secrets.randbelow(10000)
            require(port not in dest["ports"].values(), "conflicting job reservation")
            address = stage.reserve(node, dest["sha"], port)
            cfg = worker.prepare(key(dest), node, address, port, template)
        catalog.persist(path, catalog.encode(cfg))
    cfg = json.loads(trusted(path).read_bytes())
    require(cfg["release"] == key(dest) and cfg["host"] == node and cfg["id"] != current["id"]
            and cfg["ip"] != current["ip"], "wrong candidate")
    worker.binding(node, dest)
    worker.verify_parked(cfg, dest)
    if node == jobs.OLD:
        reader = jobs.releases(dest)[dest["sha"]]
        if create:
            jobs.stage_reader(reader)
        jobs.parked_reader(reader)
    return cfg


def replace(path, value):
    trusted(path)
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(catalog.encode(value))
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, path)
    stage.sync_dir(path.parent)


def operate(agent, req):
    node = agent.name
    source, dest = approved(req["source"]), approved(req["dest"])
    compatible(source, dest)
    phase, session = req["phase"], req["session"]
    require(node in MAIN and stage.database_writer(node) == req["writer"], "leader changed")
    if phase in ("stage", "parked"):
        return candidate(node, source, dest, session, phase == "stage")
    receipt = req["pair"]
    cfg = receipt["members"][node]
    pair.validate(receipt, node, cfg, session, key(dest))
    require(cfg["release"] == key(dest) and cfg == json.loads(trusted(ROOT / "candidates" / key(dest)).read_bytes()),
            "candidate changed")
    if phase == "seal":
        catalog.persist(ROOT / "pairs" / key(dest), catalog.encode(receipt))
        return True
    old = json.loads(trusted(ROOT / "pairs" / key(source)).read_bytes())
    prior = old["members"][node]
    pair.validate(old, node, prior, session, key(source))
    require(prior["release"] == key(source) and
            json.loads(trusted(ROOT / "pairs" / key(dest)).read_bytes()) == receipt,
            "unsealed pair")
    route = agent.route("status", {})
    require(not route["withdrawn"] and route["active"] == dest["ports"][node]
            and agent.checked.get(route["active"]) == key(dest), "Web not verified")
    marker = json.loads(trusted(worker.MARKER).read_bytes())
    registered = json.loads(trusted(pair.RECEIPT).read_bytes())
    require(marker in (prior, cfg) and registered in (old, receipt), "unknown Worker enrollment")
    if phase == "stop":
        require(marker == prior and registered == old, "old pair changed")
        worker.verify_parked(cfg, dest)
        stage.run("systemctl", "stop", "xz-worker.service", timeout=120)
        worker.verify_parked(prior, source)
        require(not jobs.inventory()[0], "Worker still active")
    elif phase == "enroll":
        require(stage.run("systemctl", "show", "-p", "ActiveState", "--value", "xz-worker.service")
                == "inactive" and not jobs.inventory()[0], "supervisor not stopped")
        worker.verify_parked(prior, source)
        worker.verify_parked(cfg, dest)
        replace(pair.RECEIPT, receipt)
        replace(worker.MARKER, cfg)
        worker.verify_enrollment(cfg)
    elif phase == "start":
        require(marker == cfg and registered == receipt, "enrollment incomplete")
        worker.verify_parked(prior, source)
        stage.run("systemctl", "start", "xz-worker.service")
        stage.run("systemctl", "is-active", "--quiet", "xz-worker.service")
        if node == req["writer"]:
            ready(cfg["id"], dest, cfg)
            jobs.guarded_lock(node, True)
        else:
            worker.verify_parked(cfg, dest)
    elif phase in ("released", "reader_free", "reader_held"):
        require(node == req["writer"], "not the leader")
        jobs.guarded_lock(node, phase == "reader_held", slot=1 if phase == "released" else 2)
    else:
        raise ValueError("unknown handoff operation")
    return True


def ready(cid, build, cfg=None):
    for _ in range(60):
        d = stage.inspect(cid)
        if d["State"]["Running"] and d["State"]["Health"]["Status"] == "healthy":
            jobs.healthy(d, build, reader=cfg is None, paired=True, controlled=cfg)
            return d
        time.sleep(1)
    raise TimeoutError("background job not ready")


def prepare(ctl, nodes, source, dest, create):
    compatible(source, dest)
    require(set(nodes) == set(HOSTS), "full fleet required")
    ctl.verify_jobs(nodes, source)
    writer = stage.database_writer(jobs.OLD)
    args = dict(source=key(source), dest=key(dest), writer=writer,
                session=ctl.state["ha_checkpoint"]["session"])
    members = {n: nodes[n].call("job_rotation", phase="stage" if create else "parked", **args)
               for n in MAIN}
    receipt = dict(session=args["session"], live=key(dest), members=members)
    for n in MAIN:
        pair.validate(receipt, n, members[n], args["session"], key(dest))
        require(members[n]["release"] == key(dest) and
                nodes[n].call("job_rotation", phase="seal", pair=receipt, **args) is True,
                "unconfirmed standby")
    ctl.verify_jobs(nodes, source)
    return dict(args, pair=receipt)


def finish(ctl, nodes, source, dest):
    run = ctl.state["running"]
    if "rotation" not in run:
        run["rotation"] = prepare(ctl, nodes, source, dest, False)
        run["completed"] = []
        ctl.save("verified both parked jobs")
    args = run["rotation"]
    writer = args["writer"]
    standby, = set(MAIN) - {writer}
    require(args["source"] == key(source) and args["dest"] == key(dest)
            and args["session"] == ctl.state["ha_checkpoint"]["session"], "stale rotation")
    old = jobs.releases(source)[source["sha"]]
    new = jobs.releases(dest)[dest["sha"]]
    previous = stage.inspect(jobs.reader_name(old))["Id"]
    target = stage.inspect(jobs.reader_name(new))["Id"]
    steps = [(standby, "stop"), (writer, "stop"), (writer, "released"),
             (standby, "enroll"), (writer, "enroll"), (writer, "start"), (standby, "start"),
             (jobs.OLD, "reader_stop"), (writer, "reader_free"), (jobs.OLD, "reader_start"),
             (writer, "reader_held")]
    expected = [n + " " + step for n, step in steps]
    require(run["completed"] == expected[:len(run["completed"])], "invalid handoff history")
    for node, phase in steps:
        label = node + " " + phase
        if label in run["completed"]:
            continue
        require(stage.database_writer(jobs.OLD) == writer, "writer moved during rotation")
        if phase == "reader_stop":
            jobs.parked_reader(new)
            if stage.inspect(previous)["State"]["Running"]:
                jobs.healthy(stage.inspect(previous), old, reader=True, paired=True)
                stage.docker("update", "--restart=no", previous)
                stage.docker("stop", "--timeout=-1", previous, timeout=600)
            jobs.parked_reader(old)
            require(not jobs.inventory()[1], "reader still active")
        elif phase == "reader_start":
            jobs.parked_reader(old)
            if not stage.inspect(target)["State"]["Running"]:
                require(not jobs.inventory()[1], "unexpected reader")
                jobs.parked_reader(new)
                stage.docker("start", target, timeout=90)
            d = ready(target, new)
            require(jobs.reader_redis(d, "PUBLISH", jobs.READER_CHANNEL, "{}") == "1",
                    "reader subscription not unique")
            stage.docker("update", "--restart=unless-stopped", target)
        else:
            require(nodes[node].call("job_rotation", phase=phase, **args) is True, "unconfirmed handoff")
        run["completed"].append(label)
        ctl.save("job handoff " + label)
    ctl.verify_jobs(nodes, dest)
