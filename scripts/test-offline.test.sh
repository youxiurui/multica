#!/usr/bin/env bash
set -euo pipefail
export DO_NOT_TRACK=1 NEXT_TELEMETRY_DISABLED=1
parent_net=$(readlink /proc/self/ns/net)
export parent_net
bash "$(dirname "$0")/test-offline.sh" bash -ec '
  [[ $(readlink /proc/self/ns/net) != "$parent_net" ]]
  [[ $DO_NOT_TRACK == 1 && $NEXT_TELEMETRY_DISABLED == 1 ]]
  ip -o link show up | grep -q "lo:"
  [[ -z $(ip route show default) && -z $(ip -6 route show default) ]]
'
