"""Reclaim only approved and drained trio Web generations under the rollout locks.

Keep approvals, legacy archives, legacy jobs and shared assets. A durable
intent is published before deleting anything. Only the completed receipt frees
an address, so a failed or interrupted operation cannot leak its reservation.
"""
import json
import os
from pathlib import Path
import re
import tempfile

from controller import require
from traffic import control
from trio_manifest import HOSTS, MAIN, ROOT, ROUTERS, approved, key, target, trusted
import trio_stage as stage


BASE_PORTS = dict(zip(HOSTS, (22494, 22294, 22594), strict=True))
HEX = "[0-9a-f]{64}"


def receipt(name, record, folder):
    identifier = key(record)
    directory = ROOT / folder
    if not os.path.lexists(directory):
        return None
    path = trusted(directory, directory=True) / identifier
    if not os.path.lexists(path):
        return None
    data = json.loads(trusted(path).read_bytes())
    require(data.get("host") == name and data.get("id") == identifier
            and data.get("port") == record["ports"][name] and data.get("ip") == record["ips"][name]
            and data.get("image") == record["image"] and type(data.get("remove_image")) is bool
            and re.fullmatch(HEX, data.get("container", ""))
            and re.fullmatch(HEX, data.get("archive", ""))
            and re.fullmatch(HEX, data.get("image_archive", ""))
            and data["port"] != BASE_PORTS[name], "untrusted reclamation receipt")
    return data


def archive_path(data):
    filename = f"{data['id']}-{data['port']}-{data['archive']}.tar"
    return stage.STORE / filename


def image_path(data):
    return stage.STORE / f"image-{data['image'][7:]}-{data['image_archive']}.tar"


def container_ids():
    ids = stage.docker("ps", "-aq", "--no-trunc").split()
    require(ids and all(re.fullmatch(HEX, i) for i in ids), "incomplete Docker inventory")
    return set(ids)


def reclaimed(name, record, ids=None):
    data = receipt(name, record, "reclaimed")
    if data is None:
        return False
    require(receipt(name, record, "reclaiming") is None
            and data["container"] not in (container_ids() if ids is None else ids)
            and not list(stage.STORE.glob(data["id"] + "-*.tar")),
            "reclaimed Web still present")
    return True


def protected(name, record, keep):
    require(name in HOSTS and isinstance(keep, list) and keep, "missing protected manifests")
    require(approved(key(record)) == record, "unapproved reclamation")
    require(any(r["ports"] == BASE_PORTS for r in keep), "missing original baseline")
    route = control(str(ROUTERS[name]))
    require(route["withdrawn"] is False and route["active"] != record["ports"][name]
            and not route["requests"].get(str(record["ports"][name])), "Web remains in use")
    current = {key(r): r for r in keep if r["ports"][name] == route["active"]}
    require(len(current) == 1, "live generation absent or ambiguous in keep set")
    for r in keep:
        require(approved(key(r)) == r, "unapproved protected generation")
        shared = ((record.get("config_parent") or r.get("config_parent"))
                  and record["sha"] == r["sha"] and record["image"] == r["image"])
        require((shared or (record["sha"] not in {r["sha"], *r["jobs"].values()}
                and record["image"] != r["image"]))
                and record["ports"][name] != r["ports"][name]
                and record["ips"][name] != r["ips"][name],
                "protected release, trial, job or address")
    live = stage.identity(name, target(next(iter(current.values())), name))
    require(live["State"]["Running"] and live["State"]["Health"]["Status"] == "healthy",
            "unverified current Web")
    return route["active"]


def parked(name, item, identifier):
    d = stage.identity(name, item)
    s = d["State"]
    require(d["Config"]["Labels"].get(stage.GENERATION) == identifier
            and re.fullmatch(HEX, d["Id"]) and d["Image"] == item["image"]
            and s["Status"] == "exited" and s["ExitCode"] == 0 and not s["Running"]
            and not s["OOMKilled"] and not s["Pid"]
            and d["HostConfig"]["RestartPolicy"]["Name"] == "no", "not a drained managed Web")
    return d["Id"]


def image_ids(item):
    ids = stage.docker("image", "ls", "--no-trunc", "-q", "xingzhi:" + item["version"]).split()
    require(not ids or ids == [item["image"]], "image tag was moved")
    return ids


def unshared(name, record, cid):
    image = record["image"]
    if list(stage.LEGACY.glob(record["sha"] + "-*.tar")):
        return False
    for entry in trusted(ROOT / "approved", directory=True).iterdir():
        if not re.fullmatch(HEX, entry.name) or entry.name == key(record):
            continue
        other = approved(entry.name)
        if (other["image"] == image or record["sha"] in {other["sha"], *other["jobs"].values()}):
            if receipt(name, other, "reclaimed") is None:
                return False
    meta, = json.loads(stage.docker("image", "inspect", image))
    tags = meta.get("RepoTags")
    labels = meta["Config"]["Labels"]
    require(meta["Id"] == image and labels["org.opencontainers.image.revision"] == record["sha"]
            and labels["org.opencontainers.image.version"] == record["version"],
            "unexpected retired image")
    if tags != ["xingzhi:" + record["version"]]:
        return False
    refs = stage.docker("ps", "-aq", "--no-trunc", "--filter", "ancestor=" + image).split()
    return set(refs) == ({cid} if cid else set())


def retired_worker(name, record, keep):
    """Only the exact HA pair covered by this generation's drain receipts."""
    import trio_pair as pair
    import trio_worker as worker

    identifier = key(record)
    path = ROOT / "pairs" / identifier
    if name not in MAIN or not path.exists():
        return None
    receipt = json.loads(trusted(path).read_bytes())
    cfg = receipt["members"][name]
    pair.validate(receipt, name, cfg, receipt["session"], identifier)
    active = json.loads(trusted(pair.RECEIPT).read_bytes())
    current = json.loads(trusted(worker.MARKER).read_bytes())
    require(cfg["release"] == identifier and current == active["members"][name]
            and current["release"] in {key(r) for r in keep}
            and current["id"] != cfg["id"] and current["ip"] != cfg["ip"]
            and all(key(r) != identifier and not (record["sha"] == r["jobs"]["worker"]
                    and record["catalog_sha256"] == r.get("catalog_sha256")) for r in keep),
            "protected Worker")
    worker.verify_parked(cfg, record)
    return cfg["id"]


def plan(name, item, keep):
    record = stage.manifest(name, item)
    identifier = key(record)
    if reclaimed(name, record):
        return receipt(name, record, "reclaimed")
    protected(name, record, keep)
    prior = receipt(name, record, "reclaiming")
    if prior:
        return prior
    cid = parked(name, item, identifier)
    require(image_ids(item), "retired image missing")
    archive = stage.archive(name, item)
    reference = stage.image_reference(item, False)
    backing = trusted(Path(reference["path"]))
    image_archive = backing.stem.rsplit("-", 1)[-1]
    require(re.fullmatch(HEX, image_archive), "invalid image archive")
    remove = backing.parent == stage.STORE and unshared(name, record, cid)
    data = dict(host=name, id=identifier, port=item["port"], ip=item["ips"][name],
                image=item["image"], container=cid, remove_image=remove,
                archive=archive, image_archive=image_archive)
    worker_id = retired_worker(name, record, keep)
    if worker_id:
        data["worker"] = worker_id
    require(trusted(archive_path(data)).is_file(), "unconfirmed Web archive")
    if remove:
        require(backing == image_path(data) and stage.checksum(backing) == image_archive,
                "unconfirmed image archive")
    return data


def save_intent(data):
    directories = []
    for folder in ("reclaiming", "reclaimed"):
        path = ROOT / folder
        path.mkdir(mode=0o700, exist_ok=True)
        directories.append(trusted(path, directory=True))
    stage.sync_dir(ROOT)
    before, after = [p / data["id"] for p in directories]
    if not os.path.lexists(before):
        with tempfile.NamedTemporaryFile(dir=before.parent, delete=False) as f:
            f.write(stage.encode(data))
            f.flush()
            os.fsync(f.fileno())
        os.rename(f.name, before)
        stage.sync_dir(before.parent)
    require(trusted(before).read_bytes() == stage.encode(data)
            and not os.path.lexists(after), "cleanup plan changed")
    return before, after


def forget(path, digest):
    trusted(stage.STORE, directory=True)
    require(path.parent == stage.STORE, "unmanaged archive")
    if os.path.lexists(path):
        signature = stage.file_identity(path)
        require(stage.checksum(path) == digest and stage.file_identity(path) == signature,
                "archive changed before removal")
        path.unlink()
        stage.sync_dir(stage.STORE)


def prune(name, item, keep):
    data = plan(name, item, keep)
    record = stage.manifest(name, item)
    if reclaimed(name, record):
        return data
    active = protected(name, record, keep)
    # Re-evaluate evidence under the same node lock before committing the intent.
    require(plan(name, item, keep) == data, "reclamation evidence changed")
    before, after = save_intent(data)
    cid = data["container"]
    if cid in container_ids():
        require(parked(name, item, data["id"]) == cid
                and stage.archive(name, item) == data["archive"], "retired Web changed")
        require(protected(name, record, keep) == active, "live route changed")
        stage.docker("rm", cid, timeout=30)
    require(cid not in container_ids(), "retired Web remains")
    if data.get("worker") and data["worker"] in container_ids():
        require(protected(name, record, keep) == active and
                retired_worker(name, record, keep) == data["worker"], "Worker changed")
        stage.docker("rm", data["worker"], timeout=30)
        require(data["worker"] not in container_ids(), "retired Worker remains")
    if data["remove_image"]:
        require(protected(name, record, keep) == active, "live route changed")
        if image_ids(item):
            require(unshared(name, record, None), "image has other references")
            stage.docker("image", "rm", "--no-prune", item["image"], timeout=45)
        require(not image_ids(item)
                and item["image"] not in stage.docker("image", "ls", "-aq", "--no-trunc").split(),
                "retired image remains")
        forget(image_path(data), data["image_archive"])
    forget(archive_path(data), data["archive"])
    require(not list(stage.STORE.glob(data["id"] + "-*.tar")), "unexpected Web archive")
    os.rename(before, after)
    stage.sync_dir(after.parent)
    stage.sync_dir(before.parent)
    require(reclaimed(name, record), "reclamation not durable")
    return data
