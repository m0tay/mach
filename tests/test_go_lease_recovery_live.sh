#!/usr/bin/env bash
# Live check that a VM start waits out an orphaned worker's disk lease.
# Every start (machctl vm start, mach's auto-start, engine starts) goes through
# startWorkerMode -> waitPersistentWorkerLease. Here the controller is SIGKILLed
# while its worker still runs, and a fresh controller must start the same VM.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go lease recovery live check requires Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run the Go lease recovery live check as a standard user on macOS 26 or newer" >&2
    exit 5
fi

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /tmp/mach-go-lease.XXXXXX)
controller_pid=
machine=
cycles=${MACH_LEASE_CYCLES:-3}
cleanup() {
    local result=$?
    trap - EXIT
    set +e
    if [[ -n $controller_pid ]] && kill -0 "$controller_pid" 2>/dev/null; then
        if [[ $result -ne 0 ]]; then
            "$scratch/machctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1
        fi
        if [[ -n $machine ]]; then
            "$scratch/machctl" vm stop "$machine" >/dev/null 2>&1
            "$scratch/machctl" vm rm "$machine" >/dev/null 2>&1
        fi
        kill -TERM "$controller_pid" 2>/dev/null
        wait "$controller_pid" || result=1
    fi
    leftover=$(task_workers)
    if [[ -n $leftover ]]; then
        echo "FAIL: task-owned worker processes remain: $leftover" >&2
        # shellcheck disable=SC2086
        kill -TERM $leftover 2>/dev/null
        result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Lease recovery check failed; logs and state retained at $scratch" >&2
        if [[ -f $scratch/controller.log ]]; then
            tail -n 30 "$scratch/controller.log" >&2
        fi
    fi
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

pass() { echo "PASS: $*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

# PIDs of worker processes serving this task's state. Workers re-exec as a bare
# "machd worker-..." argv, so match the worker mode plus the scratch state path.
task_workers() {
    ps -axo pid=,command= | awk -v root="$scratch/" '$3 ~ /^worker-/ && index($0, root) {print $1}'
}

export MACH_HOME="$scratch/state"
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38140}
export MACH_PROXY_ADDRESS=${MACH_PROXY_ADDRESS:-127.0.0.1:38141}
mkdir -m 700 "$MACH_HOME"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$scratch/mach-agent" ./cmd/mach-agent
codesign --force --entitlements "${MACH_GO_ENTITLEMENTS:-entitlements.plist}" --sign "${MACH_GO_SIGNING_IDENTITY:--}" "$scratch/machd"
codesign --verify "$scratch/machd"
ln -s machd "$scratch/machctl"
ln -s machd "$scratch/mach"
ctl="$scratch/machctl"
portal="$scratch/mach"

start_controller() {
    "$scratch/machd" >>"$scratch/controller.log" 2>&1 &
    controller_pid=$!
    local attempt
    for ((attempt = 0; attempt < 100; attempt++)); do
        if [[ -S $MACH_HOME/run/machd.sock ]] && "$ctl" system status >/dev/null 2>&1; then
            return 0
        fi
        kill -0 "$controller_pid" || fail "controller exited during startup"
        sleep 0.1
    done
    fail "controller not ready after 10 s"
}

wait_for_portal() {
    local label=$1 attempt
    # A fresh boot takes about a minute; allow two.
    for ((attempt = 0; attempt < 480; attempt++)); do
        if "$portal" -m "$machine" true >"$scratch/portal-$label.log" 2>&1; then
            return 0
        fi
        sleep 0.25
    done
    cat "$scratch/portal-$label.log" >&2
    fail "$label: mach -m $machine true did not become ready"
}

start_controller
"$ctl" config set rosetta false >/dev/null

machine="go-lease-$$"
"$ctl" vm create debian --name "$machine"
"$ctl" vm start "$machine" >/dev/null
wait_for_portal initial
pass "VM $machine answers before any kill"

overlap_cycles=0
for ((cycle = 1; cycle <= cycles; cycle++)); do
    orphan=$(task_workers)
    [[ -n $orphan && $orphan != *$'\n'* ]] || fail "cycle $cycle: expected exactly one worker before kill, got '${orphan:-none}'"

    kill -9 "$controller_pid"
    wait "$controller_pid" 2>/dev/null || true
    controller_pid=
    rm -f "$MACH_HOME/run/machd.sock"

    # No sleep: the orphan is still shutting its VM down when this runs.
    start_controller
    if kill -0 "$orphan" 2>/dev/null; then
        overlap=yes
        overlap_cycles=$((overlap_cycles + 1))
    else
        overlap=no
    fi
    "$ctl" vm start "$machine" >/dev/null || fail "cycle $cycle: vm start failed while orphan $orphan held the lease"
    wait_for_portal "cycle-$cycle"

    current=$(task_workers)
    [[ -n $current && $current != *$'\n'* ]] || fail "cycle $cycle: expected exactly one worker, got '${current:-none}'"
    [[ $current != "$orphan" ]] || fail "cycle $cycle: worker $orphan survived; a new worker was not started"
    kill -0 "$orphan" 2>/dev/null && fail "cycle $cycle: orphan $orphan still alive after the new worker started"
    pass "cycle $cycle: restart succeeded (overlap with orphan $orphan at vm start: $overlap), single worker $current"
done

(( overlap_cycles > 0 )) || fail "no cycle overlapped an orphaned worker; the lease wait was not exercised"

"$ctl" vm stop "$machine"
"$ctl" vm rm "$machine"
machine=
[[ -z $(task_workers) ]] || fail "worker processes remain after stop"
pass "lease recovery live check complete"
