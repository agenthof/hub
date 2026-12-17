#!/usr/bin/env bash
# Determinism + leak check for the agent build recipe.
# For each agent, for the host {os,arch} and linux/amd64: build twice (the
# second with a fresh GOCACHE), assert identical hashes, and assert the binary
# contains no forbidden strings. These are the hashes pinned in public cards.
#
# The native darwin/arm64 build is the authoritative hash for the darwin entry;
# linux/amd64 is cross-compiled with the same flags. Both are meant to be
# re-verified independently.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
host_os=$(go env GOOS)
host_arch=$(go env GOARCH)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

targets=("$host_os/$host_arch")
if [ "$host_os/$host_arch" != "linux/amd64" ]; then
  targets+=("linux/amd64")
fi

forbidden=("/Use""rs/" "/ho""me/" "$root")

# The agent set is the committed cards, not a frozen list, so a new agent is
# checked automatically (mirrors ci.yml's setup job and enroll-check.sh).
shopt -s nullglob
agents=()
for d in "$root"/agents/*/card.json; do agents+=("$(basename "$(dirname "$d")")"); done
if [ "${#agents[@]}" -eq 0 ]; then
  echo "FAIL: no agent cards found under agents/*/card.json" >&2
  exit 1
fi
for agent in "${agents[@]}"; do
  for t in "${targets[@]}"; do
    goos=${t%/*}
    goarch=${t#*/}
    h1=$("$here/build.sh" "$agent" "$goos" "$goarch" "$tmp/a")
    h2=$(GOCACHE="$tmp/cache-$agent-$goos-$goarch" "$here/build.sh" "$agent" "$goos" "$goarch" "$tmp/b")
    if [ "$h1" != "$h2" ]; then
      echo "FAIL: $agent $t non-deterministic: $h1 != $h2" >&2
      exit 1
    fi
    for s in "${forbidden[@]}"; do
      if grep -aqF -- "$s" "$tmp/a"; then
        echo "FAIL: $agent $t binary contains forbidden string: $s" >&2
        exit 1
      fi
    done
    echo "PASS: $agent $t $h1 (identical across two builds, no forbidden strings)"
  done
done

# Image form (linux/amd64 OCI): the digest a signed card's `artifact` pins. Built
# with podman, which build-image.sh pins to 4.9.3. Locally this is skipped when
# podman is absent or a different version; in CI set REQUIRE_IMAGE_CHECK=1 so a
# missing or wrong-version podman fails the job instead of skipping silently.
run_image=0
pv=""
if command -v podman >/dev/null 2>&1; then
  pv=$(podman version --format '{{.Client.Version}}' 2>/dev/null || true)
fi
if [ "$pv" = "4.9.3" ]; then
  run_image=1
elif [ -n "${REQUIRE_IMAGE_CHECK:-}" ]; then
  echo "FAIL: REQUIRE_IMAGE_CHECK is set but podman 4.9.3 is required (found ${pv:-none})" >&2
  exit 1
else
  echo "SKIP: image reproducibility check: podman 4.9.3 not on this host (found ${pv:-none}); CI covers it"
fi
if [ "$run_image" = 1 ]; then
  # The base image legitimately carries an absolute nonroot working directory, so
  # the image-metadata scan drops the generic home-dir pattern and keeps only the
  # host paths that would be a real leak; the binary's own path-freedom is covered
  # by the binary block above.
  image_forbidden=("/Use""rs/" "$root")
  # A scratch local registry proves the push/pull round-trip preserves image
  # CONTENT (the config digest, .Id) even though the manifest (registry) digest
  # differs from the local one because of layer compression. Torn down on exit.
  podman rm -f oci-check-reg >/dev/null 2>&1 || true
  podman run -d --name oci-check-reg -p 127.0.0.1:5000:5000 docker.io/library/registry:2 >/dev/null
  trap 'podman rm -f oci-check-reg >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
  sleep 2
  for agent in "${agents[@]}"; do
    # Two independent builds under different umasks: with the binary mode
    # normalized in build-image.sh the image digest must not depend on the
    # builder's umask, and --no-cache proves nothing is cached in.
    d1=$(umask 022; BUILD_IMAGE_NO_CACHE=1 "$here/build-image.sh" "$agent")
    d2=$(umask 077; BUILD_IMAGE_NO_CACHE=1 "$here/build-image.sh" "$agent")
    if [ "$d1" != "$d2" ]; then
      echo "FAIL: $agent image digest depends on the build environment: $d1 != $d2" >&2
      exit 1
    fi
    # Scan only the metadata that travels WITH the image (config + build history),
    # not podman's local storage paths.
    insp=$(podman image inspect --format '{{json .Config}}{{json .History}}' "localhost/$agent:local")
    for s in "${image_forbidden[@]}"; do
      if printf '%s' "$insp" | grep -aqF -- "$s"; then
        echo "FAIL: $agent image metadata contains forbidden string: $s" >&2
        exit 1
      fi
    done
    # Round-trip through the scratch registry: the pulled image must carry the
    # same config digest (.Id) as the built one. This is what makes "the same
    # content in two serializations" a checked fact rather than a claim - the
    # manifest digest changes, the content does not.
    builtID=$(podman image inspect --format '{{.Id}}' "localhost/$agent:local")
    podman push --tls-verify=false "localhost/$agent:local" "127.0.0.1:5000/$agent:check" >/dev/null 2>&1
    podman rmi "127.0.0.1:5000/$agent:check" >/dev/null 2>&1 || true
    podman pull --tls-verify=false "127.0.0.1:5000/$agent:check" >/dev/null 2>&1
    pulledID=$(podman image inspect --format '{{.Id}}' "127.0.0.1:5000/$agent:check")
    if [ "$builtID" != "$pulledID" ]; then
      echo "FAIL: $agent config digest changed across a registry round-trip: $builtID != $pulledID" >&2
      exit 1
    fi
    echo "PASS: $agent image $d1 (umask-independent across two builds, no forbidden strings in metadata; round-trip preserves .Id $builtID)"
  done
fi
