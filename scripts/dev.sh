#!/usr/bin/env bash
# Run a development build of Mach beside the installed one.
#
#   scripts/dev.sh controller        start the dev controller in the foreground (Ctrl-C stops it)
#   scripts/dev.sh machctl ARGS...   run the dev machctl against it
#   scripts/dev.sh mach ARGS...      enter a dev VM through the dev portal
#
# Isolation mirrors the e2e harness (tests/e2e/harness): a private state root, so a
# private controller socket, VMs, disks and SSH identity; private DNS and proxy
# addresses; a private HOME, DOCKER_CONFIG and KUBECONFIG so `docker enable` never
# rewrites the user's `mach` Docker context; and no root network helper, so named
# vmnet networks are unavailable (NAT works). The installed Mach and its VMs are
# never touched. Guests created with --share-users still see the real /Users.
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd)
bin="$repo/.build"
real_home=${HOME:?}
root=${MACH_DEV_HOME:-"$real_home/.mach-dev"}

case "$root" in
  "$real_home/.mach" | "$real_home/.mach/")
    echo "MACH_DEV_HOME must not be the installed state root ($real_home/.mach)" >&2
    exit 2
    ;;
esac

if [ ! -x "$bin/machd" ]; then
  echo "no dev build in $bin; run: just build" >&2
  exit 1
fi

export MACH_HOME="$root"
export HOME="$root/home"
export DOCKER_CONFIG="$root/home/.docker"
export KUBECONFIG="$root/home/.kube/config"
export MACH_DNS_ADDRESS="${MACH_DEV_DNS:-127.0.0.1:5364}"
export MACH_PROXY_ADDRESS="${MACH_DEV_PROXY:-127.0.0.1:28090}"
export MACH_NETWORK_SOCKET="$root/no-network-helper.sock"

command=${1:-}
[ $# -gt 0 ] && shift
case "$command" in
  controller)
    mkdir -p -m 700 "$root" "$root/home/.docker" "$root/home/.kube"
    echo "dev controller: MACH_HOME=$root dns=$MACH_DNS_ADDRESS proxy=$MACH_PROXY_ADDRESS" >&2
    exec "$bin/machd"
    ;;
  machctl | mach)
    # launchd labels are global, so system lifecycle verbs would target the
    # installed agents; the dev controller runs in the foreground instead.
    if [ "$command" = machctl ] && [ "${1:-}" = system ] && [[ "${2:-}" =~ ^(start|stop|restart|install|uninstall)$ ]]; then
      echo "the dev controller is not a launch agent; run or stop 'just dev-controller' instead" >&2
      exit 2
    fi
    exec "$bin/$command" "$@"
    ;;
  *)
    echo "usage: scripts/dev.sh controller | machctl ARGS... | mach ARGS..." >&2
    exit 2
    ;;
esac
