#!/usr/bin/env bash
# Prove a running VM survives replacing its controller with a newer machd.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go upgrade live test requires Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
macos_version=$(sw_vers -productVersion)
if (( ${macos_version%%.*} < 26 || EUID == 0 )); then
    echo "Run the Go upgrade live test as a standard user on macOS 26 or newer" >&2
    exit 5
fi

cd "$(dirname "$0")/.."
repo=$PWD
upgrade_from=${MACH_UPGRADE_FROM:-v0.18.0}
mkdir -p /private/tmp/mg
scratch=$(mktemp -d /private/tmp/mg/up.XXXX)
old_worktree="$scratch/old-tree"
old_bin="$scratch/old-bin"
new_bin="$scratch/new-bin"
machine=go-upgrade
old_controller_pid=
new_controller_pid=
old_worktree_added=0

export MACH_HOME="$scratch/state"
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38174}
export MACH_PROXY_ADDRESS=${MACH_PROXY_ADDRESS:-127.0.0.1:38175}
unset MACH_VMNET_INTERFACE MACH_VMNET_MODE

controller_is_ours() {
    local pid=$1 binary=$2 command
    command=$(ps -p "$pid" -o command= 2>/dev/null) || return 1
    [[ $command == "$binary"* ]]
}

stop_controller() {
    local variable=$1 binary=$2 pid
    # Bash 3.2 has no nameref, so read and clear the named PID explicitly.
    if [[ $variable == old ]]; then
        pid=$old_controller_pid
    else
        pid=$new_controller_pid
    fi
    [[ -n $pid ]] || return 0
    if kill -0 "$pid" 2>/dev/null; then
        controller_is_ours "$pid" "$binary" || {
            echo "refusing to signal PID $pid: not $binary" >&2
            return 1
        }
        kill -TERM "$pid"
        wait "$pid" || true
    fi
    if [[ $variable == old ]]; then
        old_controller_pid=
    else
        new_controller_pid=
    fi
}

cleanup() {
    local result=$?
    trap - EXIT
    set +e
    local ctl=$new_bin/machctl
    [[ -x $ctl ]] || ctl=$old_bin/machctl
    if [[ -x $ctl && -S $MACH_HOME/run/machd.sock ]]; then
        "$ctl" vm stop "$machine" >/dev/null 2>&1
        "$ctl" vm rm "$machine" >/dev/null 2>&1
    fi
    stop_controller new "$new_bin/machd" || result=1
    stop_controller old "$old_bin/machd" || result=1
    if (( old_worktree_added )); then
        git -C "$repo" worktree remove --force "$old_worktree" || result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Upgrade test state and logs retained at $scratch" >&2
        for log in "$scratch"/*.log; do
            [[ -f $log ]] && tail -n 30 "$log" >&2
        done
    fi
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

fail() { echo "FAIL: $*" >&2; exit 1; }

build_binaries() {
    local source=$1 bin=$2 version flags
    version=$(tr -d '[:space:]' <"$source/VERSION")
    flags="-X github.com/m0tay/mach/internal/version.Version=$version"
    mkdir -m 700 "$bin"
    (
        cd "$source"
        CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -buildvcs=false -trimpath -ldflags="$flags" -o "$bin/machd" ./cmd/mach
        CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath -ldflags="$flags" -o "$bin/mach-agent" ./cmd/mach-agent
        codesign --force --timestamp=none --entitlements entitlements.plist --sign - "$bin/machd"
    )
    codesign --verify "$bin/machd"
    ln -s machd "$bin/machctl"
    ln -s machd "$bin/mach"
}

start_controller() {
    local binary=$1 ctl=$2 log=$3 variable=$4 attempt pid
    "$binary" >>"$log" 2>&1 &
    pid=$!
    if [[ $variable == old ]]; then
        old_controller_pid=$pid
    else
        new_controller_pid=$pid
    fi
    for ((attempt = 0; attempt < 100; attempt++)); do
        if [[ -S $MACH_HOME/run/machd.sock ]] && "$ctl" system status >/dev/null 2>&1; then
            return 0
        fi
        kill -0 "$pid" 2>/dev/null || fail "controller exited during startup; see $log"
        sleep 0.1
    done
    fail "controller did not become ready; see $log"
}

wait_for_portal() {
    local portal=$1 label=$2 attempt
    for ((attempt = 0; attempt < 120; attempt++)); do
        if "$portal" -m "$machine" true >"$scratch/portal-$label.log" 2>&1; then
            return 0
        fi
        sleep 2
    done
    fail "$label: mach -m $machine true did not become ready"
}

git rev-parse --verify --quiet "$upgrade_from^{commit}" >/dev/null \
    || fail "unknown MACH_UPGRADE_FROM revision: $upgrade_from"
mkdir -m 700 "$MACH_HOME"
git worktree add --detach "$old_worktree" "$upgrade_from"
old_worktree_added=1
build_binaries "$old_worktree" "$old_bin"
build_binaries "$repo" "$new_bin"

old_ctl="$old_bin/machctl"
old_portal="$old_bin/mach"
new_ctl="$new_bin/machctl"
new_portal="$new_bin/mach"
new_version=$(tr -d '[:space:]' <VERSION)

start_controller "$old_bin/machd" "$old_ctl" "$scratch/old-controller.log" old
"$old_ctl" config set rosetta false >/dev/null
"$old_ctl" vm create debian --name "$machine" --cpus 2 --memory 2048 --disk 20 >/dev/null
"$old_ctl" vm start "$machine" >/dev/null
wait_for_portal "$old_portal" old

token=$(uuidgen)
printf '%s\n' "$token" | "$old_portal" -m "$machine" -u root sh -c 'cat > /var/tmp/upgrade-token'
old_boot_id=$("$old_portal" -m "$machine" cat /proc/sys/kernel/random/boot_id)

# Match launchd's upgrade behavior: request a clean controller shutdown.
stop_controller old "$old_bin/machd"
start_controller "$new_bin/machd" "$new_ctl" "$scratch/new-controller.log" new

[[ $("$new_ctl" version) == "machctl $new_version" ]] || fail "machctl version does not report $new_version"
"$new_ctl" vm ls --json | python3 -c 'import json,sys; sys.exit(0 if "go-upgrade" in [m["name"] for m in json.load(sys.stdin)["machines"]] else 1)' \
    || fail "vm ls --json does not include $machine"
[[ $("$new_portal" -m "$machine" cat /var/tmp/upgrade-token) == "$token" ]] || fail "token did not survive controller upgrade"
new_boot_id=$("$new_portal" -m "$machine" cat /proc/sys/kernel/random/boot_id)
if [[ $new_boot_id == "$old_boot_id" ]]; then
    echo "boot_id unchanged across controller upgrade: $new_boot_id"
else
    echo "boot_id changed across controller upgrade: $old_boot_id -> $new_boot_id"
fi

"$new_ctl" vm stop "$machine" >/dev/null
"$new_ctl" vm start "$machine" >/dev/null
wait_for_portal "$new_portal" restarted
[[ $("$new_portal" -m "$machine" cat /var/tmp/upgrade-token) == "$token" ]] || fail "token did not survive VM restart"

upload="$scratch/upload-64m.bin"
download="$scratch/download-64m.bin"
dd if=/dev/zero of="$upload" bs=1m count=64 >/dev/null 2>&1
[[ -f $upload ]] || fail "upload fixture is not a regular file"
"$new_ctl" vm upload "$machine" /var/tmp/upgrade-64m.bin <"$upload"
"$new_ctl" vm download "$machine" /var/tmp/upgrade-64m.bin >"$download"
[[ $(shasum -a 256 "$upload" | awk '{print $1}') == $(shasum -a 256 "$download" | awk '{print $1}') ]] \
    || fail "64 MiB upload/download checksum mismatch"

echo "PASS: controller upgrade retained $machine state"
