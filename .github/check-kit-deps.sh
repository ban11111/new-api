#!/usr/bin/env bash
# Run from the repository root, with the same build tags as CI.
set -euo pipefail
export GOWORK=off
host=$(go list -m)
for kit in relaykit tokenkit pluginkit; do
  # Keep go list outside a pipeline so a failed package load fails CI.
  modules=$(cd "$kit" && go list -mod=readonly -deps -test \
    -f '{{with .Module}}{{.Path}}{{with .Replace}}{{if .Version}} {{.Path}}{{end}}{{end}}{{end}}' ./...)
  for dep in $modules; do
    if [[ "$dep" == "$host" || ( "$kit" == tokenkit && "$dep" == "$host/relaykit" ) ]]; then
      echo "$kit depends on forbidden module $dep (including test dependencies)" >&2
      exit 1
    fi
  done
done
