#!/usr/bin/env bash
# fuzz: run one Go native fuzz target for a bounded time.
# Usage: scripts/fuzz.sh <pkg> <FuzzName> [fuzztime]
#   pkg       package path relative to the repo root, e.g. internal/agentkit
#   FuzzName  the Fuzz function to run (matched exactly)
#   fuzztime  go test -fuzztime value (default 30s)
# Requires go on PATH. Runs on macOS and Linux.
set -euo pipefail

if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then
	echo "usage: $0 <pkg> <FuzzName> [fuzztime]" >&2
	exit 2
fi

pkg=$1
target=$2
fuzztime=${3:-30s}

repo_root=$(cd "$(dirname "$0")/.." && pwd)
cd "$repo_root"

export GOTOOLCHAIN=local
exec go test "./${pkg}" -run '^$' -fuzz "^${target}\$" -fuzztime "$fuzztime"
