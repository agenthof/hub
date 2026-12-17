#!/usr/bin/env bash
# Disclose-check every committed agent card against the published curator key.
#
# For each agents/*/card.json this runs `agenthof enroll` WITHOUT --accept
# against a scratch installed configuration. The card is verified against the
# trusted signer and its disclosure is printed; nothing is installed. Any
# refusal (bad signature, unknown model, malformed card) fails the script.
#
# Environment:
#   AGENTHOF_BIN  path to a prebuilt agenthof binary (used as-is when set)
#   ENGINE_DIR    path to an agenthof engine checkout at the pinned commit;
#                 the binary is built from it when AGENTHOF_BIN is unset
#   REQUIRE_IMAGE_CHECK  when set, the artifact digest-match requires podman
#                 4.9.3 (CI); unset, it skips where podman 4.9.3 is unavailable
#
# Pinned engine commit: f5c134d372ee37c1e301b6dd57a5775841c7e53a
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

bin=${AGENTHOF_BIN:-}
if [ -z "$bin" ]; then
  if [ -z "${ENGINE_DIR:-}" ]; then
    echo "set AGENTHOF_BIN or ENGINE_DIR" >&2
    exit 2
  fi
  bin="$tmp/agenthof"
  go -C "$ENGINE_DIR" build -o "$bin" ./cmd/agenthof
fi

cfg="$tmp/cfg"
ctl="$tmp/ctl/control.jsonl"
mkdir -p "$cfg/agents" "$cfg/roles" "$cfg/workflows" "$tmp/ctl"

cat >"$cfg/gateway.yaml" <<'YAML'
models:
  chat: {endpoint: http://localhost:4000, model: chat, api_key_env: K}
  router: {endpoint: http://localhost:4000, model: router, api_key_env: K}
  embed: {endpoint: http://localhost:4000, model: embed, api_key_env: K}
tools:
  drive: {kind: mcp, url: "unix:///tmp/none-drive.sock", runtime: refbridge, credential_source: static_env, token_env: DK, read_only_tools: [search, readGoogleDoc]}
  memory: {kind: mcp, url: "unix:///tmp/none-mem.sock", runtime: refbridge, credential_source: static_env, token_env: MK, read_only_tools: [memory_search]}
trusted_signers:
  - {kid: f07e492a38568409cbcb459b1feac8b70e08eec00149ac1981b4f9c053412404, key: k2troapQ5SHzGpMeckKzHBUNcI517qZmiX/bw9Bl05o=}
YAML
cat >"$cfg/roles/ops.yaml" <<'YAML'
name: ops
workflows: [main]
allowed_groups: [ops]
control: [apply, enroll]
YAML
cat >"$cfg/workflows/main.yaml" <<'YAML'
name: main
steps: [{name: s, agent: orch}]
YAML
cat >"$cfg/agents/orch.yaml" <<'YAML'
name: orch
endpoint: http://localhost:9
YAML

"$bin" apply --config "$cfg" --control-log "$ctl" --as checker --groups ops >/dev/null

n=0
for card in "$root"/agents/*/card.json; do
  name=$(basename "$(dirname "$card")")
  echo "== disclose $name"
  "$bin" enroll "$card" --name "$name" --role ops --config "$cfg" \
    --control-log "$ctl" --as checker --groups ops
  n=$((n + 1))
done

[ "$n" -gt 0 ] || { echo "no cards found" >&2; exit 1; }

# Artifact format + digest match. First a podman-independent format check: any
# non-empty `artifact` must be a digest-pinned localhost image ref, so a
# malformed value is rejected even where podman is absent. Then, where podman
# 4.9.3 is available (required in CI via REQUIRE_IMAGE_CHECK), rebuild the image
# and assert the card's digest equals it: a card pinning a WRONG digest must
# fail, not merely verify its signature.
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
  echo "SKIP: artifact digest match: podman 4.9.3 not on this host (found ${pv:-none}); CI covers it"
fi
for card in "$root"/agents/*/card.json; do
  name=$(basename "$(dirname "$card")")
  want=$(python3 -c 'import json,sys
c=json.load(open(sys.argv[1]))
exts=[x for x in c["capabilities"]["extensions"] if x.get("uri")=="https://agenthof.dev/ext/agent/v1"]
ext=exts[0] if exts else c["capabilities"]["extensions"][0]
print(ext["params"].get("artifact",""))' "$card")
  [ -n "$want" ] || { echo "no artifact: $name (host-program only)"; continue; }
  if ! printf '%s' "$want" | grep -Eq '^localhost/[a-z0-9][a-z0-9-]*@sha256:[0-9a-f]{64}$'; then
    echo "FAIL: $name artifact is not a digest-pinned localhost ref: $want" >&2
    exit 1
  fi
  # The optional distribution extension names where the image is published, by
  # digest. Its value is a digest-pinned registry ref (a different digest from
  # the local build form, and registry-specific, so it is not matched against a
  # build here); assert only that it is well-formed.
  reg=$(python3 -c 'import json,sys
c=json.load(open(sys.argv[1]))
for x in c["capabilities"]["extensions"]:
    if x.get("uri")=="https://agenthof.dev/ext/distribution/v1":
        print(x.get("params",{}).get("registry","")); break' "$card")
  if [ -n "$reg" ]; then
    if ! printf '%s' "$reg" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._/:-]*@sha256:[0-9a-f]{64}$'; then
      echo "FAIL: $name registry ref is not a digest-pinned image ref: $reg" >&2
      exit 1
    fi
    echo "registry: $name -> $reg (format ok)"
  fi
  if [ "$run_image" = 1 ]; then
    got=$("$root/scripts/build-image.sh" "$name")
    if [ "$want" != "$got" ]; then
      echo "FAIL: $name card artifact $want != built image $got" >&2
      exit 1
    fi
    echo "match: $name artifact == built image ($got)"
  fi
done

echo "ok: $n card(s) disclosed"
