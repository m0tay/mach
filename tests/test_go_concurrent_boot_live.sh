#!/usr/bin/env bash
# Reproduce first-boot races by starting several fresh Debian VMs together.
# Needs Apple Silicon macOS 26 or newer and Virtualization.framework.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go concurrent boot live test requires Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run the Go concurrent boot live test as a standard user on macOS 26 or newer" >&2
    exit 5
fi

N=${N:-4}
ROUNDS=${ROUNDS:-3}
MACH_BOOT_DEADLINE=${MACH_BOOT_DEADLINE:-240}
if [[ ! $N =~ ^[1-9][0-9]*$ || ! $ROUNDS =~ ^[1-9][0-9]*$ || ! $MACH_BOOT_DEADLINE =~ ^[1-9][0-9]*$ ]]; then
    echo "N, ROUNDS, and MACH_BOOT_DEADLINE must be positive integers" >&2
    exit 2
fi

cd "$(dirname "$0")/.."
# Keep the path short: it holds the controller's Unix socket.
scratch=$(mktemp -d /tmp/mach-go-concurrent-boot.XXXXXX)
controller_pid=
created_vms=()
total_hangs=0

cleanup() {
    local result=$?
    trap - EXIT
    set +e
    for name in "${created_vms[@]}"; do
        "$scratch/machctl" vm stop "$name" >/dev/null 2>&1
        "$scratch/machctl" vm rm "$name" >/dev/null 2>&1
    done
    if [[ -n $controller_pid ]]; then
        kill -TERM "$controller_pid" 2>/dev/null
        wait "$controller_pid" || result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Concurrent boot check failed; logs and failure state retained at $scratch" >&2
        if [[ -f $scratch/controller.log ]]; then
            tail -n 30 "$scratch/controller.log" >&2
        fi
    fi
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

export MACH_HOME="$scratch/state"
# Task-owned listeners so a developer's real controller services are untouched.
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38160}
export MACH_PROXY_ADDRESS=${MACH_PROXY_ADDRESS:-127.0.0.1:38161}
mkdir -m 700 "$MACH_HOME"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$scratch/mach-agent" ./cmd/mach-agent
codesign --force --entitlements "${MACH_GO_ENTITLEMENTS:-entitlements.plist}" --sign "${MACH_GO_SIGNING_IDENTITY:--}" "$scratch/machd"
codesign --verify "$scratch/machd"
ln -s machd "$scratch/machctl"
ln -s machd "$scratch/mach"
ctl="$scratch/machctl"
portal="$scratch/mach"

"$scratch/machd" >>"$scratch/controller.log" 2>&1 &
controller_pid=$!
for ((attempt = 0; attempt < 100; attempt++)); do
    if [[ -S $MACH_HOME/run/machd.sock ]] && "$ctl" system status >/dev/null 2>&1; then
        break
    fi
    kill -0 "$controller_pid"
    sleep 0.1
done
"$ctl" system status >/dev/null
"$ctl" config set rosetta false >/dev/null

poll_vm() {
    local name=$1 log=$2
    : >"$log"
    for ((attempt = 0; attempt < MACH_BOOT_DEADLINE; attempt++)); do
        if "$portal" -m "$name" true >>"$log" 2>&1; then
            return 0
        fi
        sleep 1
    done
    return 1
}

save_failure() {
    local round=$1 name=$2 failure_dir="$scratch/failure-round-$round-$name"
    mkdir -m 700 "$failure_dir"
    "$ctl" vm logs "$name" >"$failure_dir/vm.log" 2>&1 || true
    "$ctl" vm logs "$name" --console >"$failure_dir/vm-console.log" 2>&1 || true
    "$ctl" vm inspect "$name" --json >"$failure_dir/vm-inspect.json" 2>&1 || true
    cp "$scratch/controller.log" "$failure_dir/controller.log"
    echo "FAIL: round $round VM $name missed ${MACH_BOOT_DEADLINE}s; diagnostics: $failure_dir" >&2
}

for ((round = 1; round <= ROUNDS; round++)); do
    round_vms=()
    for ((index = 1; index <= N; index++)); do
        name="boot-repro-$$-$round-$index"
        "$ctl" vm create debian --name "$name" --cpus 1 --memory 1024 >/dev/null
        round_vms+=("$name")
        created_vms+=("$name")
    done

    start_pids=()
    for name in "${round_vms[@]}"; do
        "$ctl" vm start "$name" >"$scratch/start-$name.log" 2>&1 &
        start_pids+=("$!")
    done
    for index in "${!round_vms[@]}"; do
        if ! wait "${start_pids[$index]}"; then
            echo "WARN: round $round VM ${round_vms[$index]} start command failed; polling continues" >&2
        fi
    done

    poll_pids=()
    for name in "${round_vms[@]}"; do
        poll_vm "$name" "$scratch/poll-$name.log" &
        poll_pids+=("$!")
    done
    round_hangs=0
    for index in "${!round_vms[@]}"; do
        name=${round_vms[$index]}
        if ! wait "${poll_pids[$index]}"; then
            round_hangs=$((round_hangs + 1))
            total_hangs=$((total_hangs + 1))
            save_failure "$round" "$name"
        fi
    done
    echo "ROUND $round: $round_hangs/$N VMs hung (deadline ${MACH_BOOT_DEADLINE}s)"

    for name in "${round_vms[@]}"; do
        "$ctl" vm stop "$name" >/dev/null 2>&1 || true
        "$ctl" vm rm "$name" >/dev/null 2>&1 || true
    done
done

echo "TOTAL: $total_hangs VM hangs across $ROUNDS rounds ($N VMs per round)"
if (( total_hangs != 0 )); then
    exit 1
fi
echo "PASS: concurrent first-boot check complete"
