#!/usr/bin/env bash
# Pull every published agent image for this hub, by digest, into the local
# podman store - the operator-side "fetch" step so enrolling an agent is
# `pull + enroll` instead of building from source. The engine never pulls
# (`--pull=never`); this script does, on the operator's behalf.
#
# Each agents/<name>/card.json names, in its distribution extension, the
# registry reference its image is published at (e.g.
# ghcr.io/agenthof/<name>@sha256:<digest>). This pulls exactly those pinned
# digests; a card with no distribution extension (built from source only) is
# reported and skipped.
#
# A public image needs no login. If a pull is DENIED, a stale ghcr credential
# in your container auth file is the usual cause - `podman logout ghcr.io` (or
# remove the ghcr.io entry) and retry.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
dist_uri="https://agenthof.dev/ext/distribution/v1"

shopt -s nullglob
cards=("$root"/agents/*/card.json)
if [ "${#cards[@]}" -eq 0 ]; then
  echo "no agent cards found under agents/*/card.json" >&2
  exit 1
fi

pulled=0
skipped=0
for card in "${cards[@]}"; do
  name=$(basename "$(dirname "$card")")
  # The directory name is the agent name; keep it to the card-name grammar so a
  # stray directory cannot expand into an arbitrary pull argument.
  if ! printf '%s' "$name" | grep -Eq '^[a-z0-9][a-z0-9-]*$'; then
    echo "FAIL: agent directory name is not a valid agent name: $name" >&2
    exit 1
  fi
  ref=$(python3 -c 'import json,sys
c=json.load(open(sys.argv[1]))
for x in c.get("capabilities",{}).get("extensions",[]):
    if x.get("uri")==sys.argv[2]:
        print(x.get("params",{}).get("registry","")); break' "$card" "$dist_uri")
  if [ -z "$ref" ]; then
    echo "skip: $name has no distribution extension (built from source only)"
    skipped=$((skipped + 1))
    continue
  fi
  if ! printf '%s' "$ref" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._/:-]*@sha256:[0-9a-f]{64}$'; then
    echo "FAIL: $name registry ref is not a digest-pinned image reference: $ref" >&2
    exit 1
  fi
  echo "pull: $name <- $ref"
  podman pull "$ref"
  pulled=$((pulled + 1))
done

echo "done: pulled $pulled image(s), skipped $skipped"
