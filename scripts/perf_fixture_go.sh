#!/usr/bin/env bash
# Disposable Go benchmark fixture: a signed scratch controller in a private
# MACH_HOME with one running Debian VM matching the checked-in baseline VM.
#
#   scripts/perf_fixture_go.sh up   ROOT NAME   (ROOT must not exist)
#   scripts/perf_fixture_go.sh down ROOT NAME
#
# Layout: ROOT/bin (signed machd, mach-agent, machctl/mach symlinks),
# ROOT/state (MACH_HOME), ROOT/machd.pid, ROOT/controller.log.
# Keep ROOT short (e.g. /private/tmp/mg/f1): MACH_HOME holds a Unix socket.
set -euo pipefail

CPUS=2
MEMORY_MIB=2048
DISK_GIB=20
DISTRO=debian

usage() {
    echo "usage: $0 up|down ROOT NAME" >&2
    exit 2
}
[[ $# -eq 3 ]] || usage
action=$1
root=$2
name=$3
[[ $action == up || $action == down ]] || usage
[[ $root == /* ]] || { echo "ROOT must be an absolute path" >&2; exit 2; }
root=${root%/}

repo=$(cd "$(dirname "$0")/.." && pwd)
bin="$root/bin"
state="$root/state"
pidfile="$root/machd.pid"

export MACH_HOME="$state"
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38130}
export MACH_PROXY_ADDRESS=${MACH_PROXY_ADDRESS:-127.0.0.1:38131}

controller_is_ours() {
    local pid=$1 command
    command=$(ps -p "$pid" -o command= 2>/dev/null) || return 1
    [[ $command == "$bin/machd"* ]]
}

up() {
    if [[ -e $root ]]; then
        echo "$root already exists; choose a new ROOT or run: $0 down $root $name" >&2
        exit 2
    fi
    if (( ${#state} > 60 )); then
        echo "ROOT is too long for the controller Unix socket path; use a shorter one" >&2
        exit 2
    fi
    mkdir -p -m 700 "$root"
    mkdir -m 700 "$bin" "$state"

    cd "$repo"
    CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$bin/machd" ./cmd/mach
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$bin/mach-agent" ./cmd/mach-agent
    codesign --force --entitlements "${MACH_GO_ENTITLEMENTS:-entitlements.plist}" \
        --sign "${MACH_GO_SIGNING_IDENTITY:--}" "$bin/machd"
    codesign --verify "$bin/machd"
    ln -s machd "$bin/machctl"
    ln -s machd "$bin/mach"
    ctl="$bin/machctl"

    nohup "$bin/machd" >>"$root/controller.log" 2>&1 </dev/null &
    local pid=$!
    echo "$pid" >"$pidfile"
    local attempt
    for ((attempt = 0; attempt < 100; attempt++)); do
        if "$ctl" system status >/dev/null 2>&1; then
            break
        fi
        kill -0 "$pid" 2>/dev/null || { echo "machd exited early; see $root/controller.log" >&2; exit 1; }
        sleep 0.1
    done
    "$ctl" system status >/dev/null
    "$ctl" config set rosetta false >/dev/null

    "$ctl" vm create "$DISTRO" --name "$name" --cpus "$CPUS" --memory "$MEMORY_MIB" --disk "$DISK_GIB"
    "$ctl" vm start "$name" >/dev/null
    for ((attempt = 0; attempt < 120; attempt++)); do
        if "$bin/mach" -m "$name" true >/dev/null 2>&1; then
            break
        fi
        sleep 2
    done
    "$bin/mach" -m "$name" true

    "$ctl" vm inspect "$name" --json
    echo "export MACH_HOME=$state"
    echo "export MACH_DNS_ADDRESS=$MACH_DNS_ADDRESS MACH_PROXY_ADDRESS=$MACH_PROXY_ADDRESS"
    echo "bin dir: $bin"
}

down() {
    [[ -d $root ]] || { echo "$root does not exist; nothing to do" >&2; return 0; }
    local status=0
    if [[ -x $bin/machctl && -S $state/run/machd.sock ]]; then
        "$bin/machctl" vm stop "$name" >/dev/null 2>&1 || true
        "$bin/machctl" vm rm "$name" >/dev/null 2>&1 || true
    fi
    if [[ -f $pidfile ]]; then
        local pid
        pid=$(<"$pidfile")
        if [[ $pid =~ ^[0-9]+$ ]] && controller_is_ours "$pid"; then
            kill -TERM "$pid" 2>/dev/null || true
            local attempt
            for ((attempt = 0; attempt < 100; attempt++)); do
                kill -0 "$pid" 2>/dev/null || break
                sleep 0.2
            done
            if kill -0 "$pid" 2>/dev/null; then
                echo "controller $pid did not exit; see $root/controller.log" >&2
                status=1
            fi
        else
            echo "pid in $pidfile is not our machd; not signalling it" >&2
        fi
    fi
    (( status == 0 )) && echo "down: controller stopped; $root retained (logs, state); remove it yourself when done"
    return "$status"
}

"$action"
