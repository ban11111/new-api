"""Prepare a stopped, uniquely named worker from the host's existing Compose config.

Run under the host deployment lock. Never edits the serving Compose project.
The input manifest must already be approved and the image loaded locally.
"""

import argparse
import contextlib
import sys
import json
import os
import subprocess
from pathlib import Path

from node import ROOT, docker, identity

from controller import require, validate


def worker(config, release, index, sql_limit, redis_limit):
    validate(release)
    port = release["ports"][index]
    name = f"xingzhi-release-{port}"
    networks = ["default"]
    if index == 0:
        address = release["primary_ip"]
        require(
            address in {f"172.30.43.{n}" for n in range(20, 255)},
            "invalid dedicated address",
        )
        networks = {"default": {"ipv4_address": address}}
    service = config["services"]["gateway"]
    require(
        0 < sql_limit <= int(service["environment"]["SQL_MAX_OPEN_CONNS"])
        and 0 < redis_limit <= int(service["environment"]["REDIS_POOL_SIZE"]),
        "invalid pool limits",
    )
    require(set(service["networks"]) == {"default"}, "unexpected network")
    network = config["networks"]["default"]["name"]
    require(network == "xingzhi_default", "unexpected gateway network")
    require(
        {v["target"] for v in service["volumes"]} == {"/data", "/run/starlace-email"},
        "unreviewed volume configuration",
    )
    require(
        all(v["type"] == "bind" for v in service["volumes"]), "unexpected volume type"
    )
    require(
        all(
            v.get("read_only")
            for v in service["volumes"]
            if v["target"] == "/run/starlace-email"
        ),
        "email mount must remain read-only",
    )
    # Compose interpolates dollar signs even on stdin. Escape literal values
    # after resolving the original config, and never print or persist secrets.
    service = dict(
        service,
        container_name=name,
        image="xingzhi:" + release["version"],
        restart="no",
        networks=networks,
        ports=[f"127.0.0.1:{port}:3000"],
        tmpfs=["/run/generation:mode=0700,size=1m"],
    )
    service["environment"] = dict(
        service["environment"],
        NODE_TYPE="slave",
        NODE_NAME=name,
        GENERATION_CONTROL_DIR="/run/generation",
        SQL_MAX_OPEN_CONNS=str(sql_limit),
        SQL_MAX_IDLE_CONNS=str(
            min(sql_limit, int(service["environment"]["SQL_MAX_IDLE_CONNS"]))
        ),
        REDIS_POOL_SIZE=str(redis_limit),
    )
    return {
        "services": {"worker": service},
        "networks": {"default": {"external": True, "name": network}},
    }


def verify_image(image, sha, version):
    info = json.loads(docker("image", "inspect", image))[0]
    labels = info["Config"]["Labels"] or {}
    require(
        labels.get("org.opencontainers.image.revision") == sha
        and labels.get("org.opencontainers.image.version") == version,
        "image mismatch",
    )
    # Pinned linux/amd64 Debian diff ID, packages, licenses, /data, one binary.
    # Review the base and layer budget together when updating the Dockerfile.
    layers = info["RootFS"]["Layers"]
    require(
        len(layers) == 5
        and layers[0] == "sha256:6143ee9e3de07e6ca35edaf392cf93dea566a5bcd0d3696607ae6c324193d099",
        "unexpected gateway image layers; rebuild with ops/rollout/build-image.sh",
    )


def main():
    if len(sys.argv) == 3 and sys.argv[1] in ("--select-ip", "--check-ip"):
        from gateway_pool import select
        print(select(sys.argv[2], check_only=sys.argv[1] == "--check-ip"))
        return
    parser = argparse.ArgumentParser()
    parser.add_argument("manifest", type=Path)
    parser.add_argument("host", choices=["vps-1", "vps"])
    parser.add_argument("--sql-limit", type=int, required=True)
    parser.add_argument("--redis-limit", type=int, required=True)
    args = parser.parse_args()
    release = json.loads(args.manifest.read_text())
    validate(release)
    os.chdir(ROOT)
    index = int(args.host == "vps")
    require((ROOT / "Caddyfile").exists() == (index == 0), "wrong host")
    verify_image("xingzhi:" + release["version"], release["sha"], release["version"])
    config = json.loads(docker("compose", "config", "--format", "json"))
    spec = worker(config, release, index, args.sql_limit, args.redis_limit)
    name = spec["services"]["worker"]["container_name"]
    require(
        not docker("ps", "-aq", "--filter", "name=^/" + name + "$"),
        "container name reserved",
    )
    guard = contextlib.nullcontext()
    if index == 0:
        from gateway_pool import staging_address
        guard = staging_address(release, spec["services"]["worker"])
    with guard:
        from release_backup import deployment_files, snapshot
        snapshot(release, deployment_files())
        subprocess.run(
            [
                "docker",
                "compose",
                "-p",
                name,
                "-f",
                "-",
                "create",
                "--no-recreate",
                "--pull",
                "never",
                "--no-build",
                "worker",
            ],
            input=json.dumps(spec).replace("$", "$$"),
            text=True,
            check=True,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=90,
        )
        info = identity(dict(release, port=release["ports"][index]))
        require(info["State"]["Status"] == "created", "candidate unexpectedly started")
    print(name, release["sha"], "staged")


if __name__ == "__main__":
    main()
