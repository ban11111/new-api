#!/bin/sh
# Run under the deployment lock, after staging and validating the replacement.
set -eu
cd "$(dirname "$0")"
id=$(docker compose ps -q checkout)
test -n "$id"
if [ "$(docker inspect -f '{{index .Config.Labels "win.arcbridgefde.shutdown"}}' "$id")" != graceful-v1 ]; then
    echo "Old checkout lacks graceful shutdown. Verify initial drain manually." >&2
    exit 1
fi
started=$(docker inspect -f '{{.State.StartedAt}}' "$id")
# A timeout on the Docker daemon would escalate to SIGKILL.
docker stop --timeout -1 "$id"
test "$(docker inspect -f '{{.State.Status}}:{{.State.ExitCode}}:{{.State.OOMKilled}}' "$id")" = exited:0:false
docker logs --since "$started" "$id" 2>&1 | grep -q 'FDE shutdown complete$'
echo "FDE checkout drained and stopped"
