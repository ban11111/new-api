#!/bin/sh
set -eu
cd "$(git rev-parse --show-toplevel)"
case "${1-}" in
  "") suite=rehearse.py;;
  --trio) suite=rehearse_trio.py;;
  *) exit 2;;
esac
dir=$(mktemp -d)
id=$(docker create caddy@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0)
trap 'docker rm "$id" >/dev/null' EXIT
docker cp "$id":/usr/bin/caddy "$dir/caddy"
arch=$(docker run --rm --network none python:3.13.16-alpine3.24 uname -m)
case "$arch" in
  aarch64) arch=arm64;;
  x86_64) arch=amd64;;
  *) exit 1;;
esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -o "$dir/router" ./cmd/generation-router
docker run --rm --network none -v "$dir/caddy:/caddy:ro" -v "$dir/router:/router:ro" \
 -v "$PWD/ops/rollout:/suite:ro" python:3.13.16-alpine3.24 python -B "/suite/$suite"
