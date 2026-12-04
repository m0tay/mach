#!/usr/bin/env bash
# Live check of the macOS mach.local host resolver against a private Go
# controller. Needs a terminal: dns enable/disable prompt for sudo.
set -euo pipefail

resolver=/etc/resolver/mach.local
if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go resolver live check requires Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run the Go resolver live check as a standard user on macOS 26 or newer" >&2
    exit 5
fi
if [[ ! -t 0 ]]; then
    echo "Run this from a terminal: dns enable/disable only use sudo when stdin is a terminal, so without one the resolver file would never be written." >&2
    exit 5
fi
if [[ -e $resolver ]]; then
    echo "$resolver already exists; refusing to touch an existing resolver setup. Remove it yourself and retry." >&2
    exit 5
fi

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /tmp/mach-go-resolver.XXXXXX)
controller_pid=
machine=
cleanup() {
    local result=$?
    trap - EXIT
    set +e
    if [[ -n $controller_pid ]]; then
        if [[ $result -ne 0 ]]; then
            "$scratch/machctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1
        fi
        if [[ -n $machine ]]; then
            "$scratch/machctl" vm stop "$machine" >/dev/null 2>&1
            "$scratch/machctl" vm rm "$machine" >/dev/null 2>&1
        fi
        if [[ -e $resolver ]]; then
            "$scratch/machctl" dns disable >/dev/null
        fi
        kill -TERM "$controller_pid" 2>/dev/null
        wait "$controller_pid" || result=1
    fi
    if [[ -e $resolver ]]; then
        echo "FAIL: $resolver is STILL PRESENT. Remove it with:  sudo rm -f $resolver" >&2
        result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Resolver check failed; logs and state retained at $scratch" >&2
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

export MACH_HOME="$scratch/state"
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38120}
mkdir -m 700 "$MACH_HOME"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$scratch/mach-agent" ./cmd/mach-agent
codesign --force --entitlements "${MACH_GO_ENTITLEMENTS:-entitlements.plist}" --sign "${MACH_GO_SIGNING_IDENTITY:--}" "$scratch/machd"
codesign --verify "$scratch/machd"
ln -s machd "$scratch/machctl"
ln -s machd "$scratch/mach"
ctl="$scratch/machctl"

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

machine="go-resolver-$$"
"$ctl" vm create debian --name "$machine"
"$ctl" vm start "$machine" >/dev/null
vm_ip=
for ((attempt = 0; attempt < 60; attempt++)); do
    vm_ip=$("$ctl" vm inspect "$machine" --json 2>/dev/null | python3 -c 'import ipaddress,json,sys; print(ipaddress.IPv4Address(json.load(sys.stdin)["machine"]["ip_address"]))' 2>/dev/null) || vm_ip=
    [[ -n $vm_ip ]] && break
    sleep 1
done
[[ -n $vm_ip ]] || fail "no IPv4 for $machine after 60 s"
pass "VM $machine running at $vm_ip"

echo "Enabling DNS; enter your sudo password if prompted."
"$ctl" dns enable
dns_json=$("$ctl" dns status --json)
python3 - "$dns_json" <<'PY' || fail "dns status after enable: $dns_json"
import json, sys
s = json.loads(sys.argv[1])
assert s["enabled"] is True and s["resolver"] == "configured" and s["reachable"] is True, s
PY
pass "dns status: enabled, resolver configured, listener reachable"

resolved=
for ((attempt = 0; attempt < 15; attempt++)); do
    resolved=$(dscacheutil -q host -a name "$machine.mach.local" | awk '$1 == "ip_address:" {print $2; exit}')
    [[ $resolved == "$vm_ip" ]] && break
    sleep 1
done
[[ $resolved == "$vm_ip" ]] || fail "$machine.mach.local resolved to '${resolved:-nothing}', expected $vm_ip"
pass "$machine.mach.local resolves to $vm_ip through the system resolver"

echo "Disabling DNS; enter your sudo password if prompted."
"$ctl" dns disable
[[ ! -e $resolver ]] || fail "$resolver still exists after dns disable"
dns_json=$("$ctl" dns status --json || true)
python3 - "$dns_json" <<'PY' || fail "dns status after disable: $dns_json"
import json, sys
s = json.loads(sys.argv[1])
assert s["enabled"] is False and s["resolver"] == "absent", s
PY
pass "resolver file removed; dns status reports absent"

"$ctl" vm stop "$machine"
"$ctl" vm rm "$machine"
machine=
pass "resolver live check complete"
