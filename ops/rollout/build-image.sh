#!/bin/sh
# Run once on the build host. Distribute the same saved image to both nodes.
set -eu
: "${RELEASE_SHA:?}" "${RELEASE_VERSION:?}"
binary=${1:?expected path to verified Linux amd64 new-api}
root=$(cd "$(dirname "$0")/../.." && pwd)
tree=$(git -C "$root" rev-parse --verify "$RELEASE_SHA^{tree}")
context=$(mktemp -d)
trap 'rm -rf "$context"' EXIT
cp "$binary" "$context/new-api"
cp "$root"/Dockerfile "$root"/LICENSE "$root"/NOTICE "$root"/THIRD-PARTY-LICENSES.md "$context/"
docker buildx build --platform linux/amd64 --target prebuilt --load \
    --label "xingzhi.catalog=postgres-v1" \
    --label "xingzhi.runtime=postgres-v1" \
    --label "xingzhi.source.tree=$tree" \
    --label "org.opencontainers.image.revision=$RELEASE_SHA" \
    --label "org.opencontainers.image.version=$RELEASE_VERSION" \
    --iidfile "$context/id" "$context"
image=$(cat "$context/id")
(
    cd "$root/ops/rollout"
    python3 -B -c 'import stage, sys; stage.verify_image(*sys.argv[1:])' \
        "$image" "$RELEASE_SHA" "$RELEASE_VERSION"
)
digest=$(shasum -a 256 "$binary" | cut -d ' ' -f1)
docker run --rm --platform linux/amd64 --network none --read-only \
    --entrypoint sha256sum "$image" /new-api | grep -Fx "$digest  /new-api"
test "$(docker run --rm --platform linux/amd64 --network none --read-only "$image" --version)" = "$RELEASE_VERSION"
docker tag "$image" "xingzhi:$RELEASE_VERSION"
