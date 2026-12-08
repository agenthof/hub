#!/usr/bin/env bash
# Reproducible OCI image for one agent (linux/amd64), built with podman so the
# image digest reproduces. Prints `localhost/<agent>@sha256:<digest>`: a signed
# card's `artifact` pins that digest, and refspawn's podman tier admits the agent
# only if the running image's digest set contains it.
#
# The binary is cross-compiled by scripts/build.sh (which pins go1.27.4 and the
# reproducible flags), has its file mode normalized, and is COPY'd into the
# pinned distroless base. The image build never compiles, so it never emulates a
# foreign-arch toolchain. Requires go1.27.4 (for build.sh) and podman on the same
# host; CI (Ubuntu amd64) and a Linux dev have both. The card's host-program hash
# is the independent macOS/Seatbelt form; this image is the Linux/podman form.
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <agent>" >&2
  exit 2
fi
agent=$1
root=$(cd "$(dirname "$0")/.." && pwd)

# Canonical lowercase name (same guard as build.sh): keeps "$agent" inside agents/
# and prevents a case-variant from building a wrong-named image.
if [[ ! "$agent" =~ ^[a-z0-9][a-z0-9-]*$ ]]; then
  echo "unknown agent: $agent" >&2
  exit 2
fi
if [ ! -d "$root/agents/$agent" ]; then
  echo "unknown agent: $agent (no agents/$agent directory)" >&2
  exit 2
fi

# The image digest reproduces only on the pinned builder. The base image is
# pinned by digest in the Containerfile; the podman/buildah version is the other
# builder knob (podman 4.9.3 bundles buildah 1.33.7, the Ubuntu 24.04 / CI build).
want_podman=4.9.3
have_podman=$(podman version --format '{{.Client.Version}}' 2>/dev/null || true)
if [ "$have_podman" != "$want_podman" ]; then
  echo "build-image.sh needs podman $want_podman (found ${have_podman:-none}); the pinned digest does not reproduce on other builders" >&2
  exit 1
fi

# Cross-compile the reproducible linux/amd64 binary into a tiny staging context
# (build.sh enforces go1.27.4 and the flags). A COPY-only image build follows.
ctx=$(mktemp -d)
trap 'rm -rf "$ctx"' EXIT
"$root/scripts/build.sh" "$agent" linux amd64 "$ctx/agent" >/dev/null
# Normalize the binary mode so the image digest does not depend on the builder's
# umask: go writes the file as 0777 masked by umask, COPY preserves that mode into
# the layer, and `--timestamp 0` normalizes timestamps but not modes.
chmod 0755 "$ctx/agent"
cp "$root/deploy/agent.Containerfile" "$ctx/Containerfile"

# BUILD_IMAGE_NO_CACHE=1 forces a from-scratch build so build-check can prove the
# digest reproduces across two INDEPENDENT builds (not a cache replay).
nocache=()
[ -n "${BUILD_IMAGE_NO_CACHE:-}" ] && nocache=(--no-cache)

tag="localhost/$agent:local"
# --timestamp 0 normalizes image + layer timestamps; the base is pinned by digest.
podman build --platform linux/amd64 --timestamp 0 ${nocache[@]+"${nocache[@]}"} \
  -f "$ctx/Containerfile" -t "$tag" "$ctx" >&2

digest=$(podman image inspect --format '{{.Digest}}' "$tag")
echo "localhost/$agent@$digest"
