#!/usr/bin/env bash
# Linux only. Start all cooperating test services inside the same invocation.
set -euo pipefail
export DO_NOT_TRACK=1 NEXT_TELEMETRY_DISABLED=1
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local npm_config_offline=true
if (( $# == 0 )); then
  echo "usage: bash scripts/test-offline.sh COMMAND [ARG ...]" >&2
  exit 2
fi
exec unshare --user --map-root-user --net -- bash -euo pipefail -c '
  ip link set lo up
  interfaces=$(ip -o link show | cut -d: -f2)
  [[ $interfaces == " lo" ]]
  [[ $DO_NOT_TRACK == 1 && $NEXT_TELEMETRY_DISABLED == 1 ]]
  exec "$@"
' offline "$@"
