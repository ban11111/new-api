"""Retain the serving, verified fallback and bootstrap gateways under both rollout locks."""

import hashlib
import json
from pathlib import Path

from controller import require, target, validate
from node import ROOT, SOCKET, check, control, docker, identity, retire, warm


def probe_standby(item, baseline):
    validate(baseline)
    require(baseline.get("baseline") and baseline["ports"] == [22000, 22001],
            "missing bootstrap manifest")
    legacy = json.loads(docker("inspect", "xingzhi-gateway-1"))[0]
    require(legacy["Config"]["Labels"]["org.opencontainers.image.revision"] == baseline["sha"]
            and docker("image", "inspect", "-f", "{{.Id}}", "xingzhi:" + baseline["version"])
            == legacy["Image"], "bootstrap image changed")
    if (ROOT / "Caddyfile").exists():
        require(not legacy["State"]["Running"], "legacy master running")
    else:
        require(legacy["State"]["Running"] and legacy["State"]["Health"]["Status"] == "healthy",
                "bootstrap replica unhealthy")

    require(not item.get("baseline"), "cannot rehearse the legacy master")
    info = identity(item)
    route = control(SOCKET)
    require(not route["withdrawn"] and route["active"] != item["port"]
            and not route["requests"].get(str(item["port"])), "standby in use")
    require(info["HostConfig"]["RestartPolicy"]["Name"] == "no", "unexpected standby policy")
    tag = "xingzhi:" + item["version"]
    require(docker("image", "inspect", "-f", "{{.Id}}", tag) == info["Image"],
            "standby tag changed")
    if (ROOT / "Caddyfile").exists():
        from background import verify_job, worker_definition

        job = worker_definition(item)["services"]["worker"]
        owner = verify_job(job, info["Image"])
        require(owner["State"]["Status"] in ("created", "exited")
                and owner["State"]["ExitCode"] == 0
                and owner["HostConfig"]["RestartPolicy"]["Name"] == "no",
                "standby worker not safely parked")
    try:
        warm(item, standby=True)
        check(item)
    finally:
        if identity(item)["State"]["Running"]:
            require(retire(item), "standby still draining")
    stopped = identity(item)
    require(stopped["Id"] == info["Id"] and stopped["State"]["Status"] == "exited"
            and stopped["State"]["ExitCode"] == 0, "standby did not exit cleanly")
    return info["Image"]


def reclaim(item, keep, plan=None):
    """Inspect first, then repeat all checks before removing only those exact IDs."""
    validate(item)
    primary = (ROOT / "Caddyfile").exists()
    port = item["ports"][int(not primary)]
    require(len(set(keep)) == 3 and not item.get("baseline") and port == item["port"] and port not in (22000, 22001)
            and item["sha"] not in keep, "protected generation")
    route = control(SOCKET)
    require(not route["withdrawn"] and route["active"] != port
            and not route["requests"].get(str(port)), "generation in use")
    tag = "xingzhi:" + item["version"]
    ids = docker("image", "ls", "--no-trunc", "-q", tag).split()
    names = {f"/xingzhi-release-{port}": "slave"}
    if primary:
        names["/xingzhi-background-" + item["sha"][:12]] = "worker"
    containers = []
    for row in docker("ps", "-a", "--no-trunc", "--format", "{{.ID}} {{.Names}}").splitlines():
        cid, name = row.split()
        if "/" + name in names:
            containers.append(cid)
    if not ids:
        require(not containers and plan is None, "retired image missing")
        return None
    require(len(ids) == 1, "ambiguous image")
    image = json.loads(docker("image", "inspect", ids[0]))[0]
    labels = image["Config"]["Labels"]
    require(image["RepoTags"] == [tag] and labels["org.opencontainers.image.revision"] == item["sha"]
            and labels["org.opencontainers.image.version"] == item["version"], "unexpected retired image")
    refs = docker("ps", "-aq", "--no-trunc", "--filter", "ancestor=" + ids[0]).split()
    require(sorted(refs) == sorted(containers), "image has other dependents")
    for cid in containers:
        info = json.loads(docker("inspect", cid))[0]
        role = names[info["Name"]]
        require(info["Image"] == ids[0] and info["Config"]["Image"] == tag
                and "NODE_TYPE=" + role in info["Config"]["Env"]
                and info["State"]["Status"] in ("created", "exited")
                and info["State"]["ExitCode"] == 0
                and info["HostConfig"]["RestartPolicy"]["Name"] == "no"
                and all(m["Type"] == "bind" for m in info["Mounts"]), "unsafe retired container")
    for url, digest in item["assets"].items():
        with (Path(SOCKET).parent / url[1:]).open("rb") as asset:
            require(hashlib.file_digest(asset, "sha256").hexdigest() == digest,
                    "historical asset unavailable")
    current = [ids[0], *sorted(containers)]
    if plan is None:
        return current
    require(plan == current, "cleanup plan changed")
    for cid in containers:
        docker("rm", cid)
    docker("image", "rm", "--no-prune", ids[0])
    require(not docker("image", "ls", "-q", tag), "retired image still present")
    return current


def maintain(journal, fleet):
    """Called only by the server after reconciliation, while holding the journal lock."""
    state = journal.read()
    live, previous = state["live"], state["previous"]
    if (state["frozen"] or state["pending"] or state["running"] or not previous
            or previous.get("baseline") or any(not r.get("baseline") for r in state["retired"])
            or (state.get("retention_verified") == live["sha"]
                and state.get("backups_verified") == live["sha"])):
        return
    baseline = [r for r in state["retired"] if r.get("baseline")]
    require(len(baseline) == 1 and previous["sha"] in live["compatible"], "missing fallback")
    keep = [live["sha"], previous["sha"], baseline[0]["sha"]]
    require(len(set(keep)) == 3, "ambiguous retention set")
    obsolete = state.get("obsolete", {})
    for sha in [previous["sha"], *obsolete]:
        require(sorted(state["retirement"].get(sha, [])) == [0, 1], "incomplete drain")
    fleet.guard(previous)
    require(fleet.available(previous), "insufficient rollback capacity")
    images = [
        node.call("standby", target=target(previous, i), baseline=baseline[0])
        for i, node in enumerate(fleet.nodes)
    ]
    require(len(images) == 2 and images[0] and images[0] == images[1], "rollback images differ")
    plans = []
    for sha, release in obsolete.items():
        require(sha == release["sha"] and sha not in keep, "protected release")
        for i, node in enumerate(fleet.nodes):
            args = dict(target=target(release, i), keep=keep)
            plan = node.call("reclaim", **args)
            if plan:
                plans.append((node, args, plan))
    for i, node in enumerate(fleet.nodes):
        route = node.control()
        require(not route["withdrawn"] and route["active"] == live["ports"][i], "live changed")
        node.check(target(live, i))
    backups = dict(keep=[live, previous, baseline[0]], obsolete=list(obsolete.values()))
    archives = [(node, node.call("backups", **backups)) for node in fleet.nodes]
    if plans or any(names for _, names in archives):
        fleet.guard(previous)
    for node, args, plan in plans:
        node.call("reclaim", **args, plan=plan)
    for node, names in archives:
        if names:
            node.call("backups", **backups, plan=names)
    state["backups_verified"] = live["sha"]
    state["retention_verified"] = live["sha"]
    state["obsolete"] = {}
    removed = sum(len(names) for _, names in archives)
    journal.write(state, f"rollback verified {previous['sha']}, reclaimed {len(plans)} node images"
                         f" and {removed} release backups")
