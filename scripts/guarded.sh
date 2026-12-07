#!/usr/bin/env bash
# Run a command hermetically and prove the host was left alone.
# Usage: scripts/guarded.sh [--keep-home] COMMAND...
# Snapshots the user's real Mach-related host state, runs COMMAND with a
# throwaway HOME, MACH_HOME, DOCKER_CONFIG and KUBECONFIG, then verifies the
# snapshot. Exits non-zero if COMMAND failed or the host changed.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
export TMPDIR="${MACH_TEST_TMPDIR:-/private/tmp/mg}"
mkdir -p "$TMPDIR"
real_home="$HOME"
dir=$(mktemp -d "$TMPDIR/guard.XXXXXX")
python3 "$here/machine_guard.py" snapshot "$dir/host.json" --home "$real_home" || exit 1
(
  export HOME="$dir/home" MACH_HOME="$dir/mach" DOCKER_CONFIG="$dir/home/.docker" KUBECONFIG="$dir/home/.kube/config"
  export MACH_DNS_ADDRESS=127.0.0.1:0 MACH_PROXY_ADDRESS=127.0.0.1:0
  # Go and Nix caches stay where they are; only HOME-relative product state moves.
  export GOCACHE="${GOCACHE:-$(env HOME="$real_home" go env GOCACHE)}" GOMODCACHE="${GOMODCACHE:-$(env HOME="$real_home" go env GOMODCACHE)}" GOPATH="${GOPATH:-$real_home/go}"
  export XDG_CACHE_HOME="${XDG_CACHE_HOME:-$real_home/.cache}"
  mkdir -p "$HOME/.docker" "$HOME/.kube" "$MACH_HOME"
  "$@"
)
rc=$?
python3 "$here/machine_guard.py" verify "$dir/host.json" --home "$real_home"
guard=$?
rm -rf "$dir"
if [ "$guard" -ne 0 ]; then
  echo "machine guard: FAILED — host state changed during: $*" >&2
  exit 3
fi
exit "$rc"
