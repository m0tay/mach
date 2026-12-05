#!/usr/bin/env bash
# Live check of machctl vm export/import against a private Debian VM.
# Needs Apple Silicon macOS 26 or newer and Virtualization.framework.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go export/import live tests require Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run Go export/import live tests as a standard user on macOS 26 or newer" >&2
    exit 5
fi

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /tmp/mach-go-export-import.XXXXXX)
controller_pid=
source_machine="export-$$"
imported_machine="${source_machine}-imported"
cleanup() {
    local result=$?
    trap - EXIT
    set +e
    if [[ -n $controller_pid ]]; then
        if [[ $result -ne 0 ]]; then
            "$scratch/machctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1
        fi
        for name in "$imported_machine" "$source_machine"; do
            "$scratch/machctl" vm stop "$name" >/dev/null 2>&1
            "$scratch/machctl" vm rm "$name" >/dev/null 2>&1
        done
        if kill -0 "$controller_pid" 2>/dev/null; then
            kill -TERM "$controller_pid" 2>/dev/null
            wait "$controller_pid" || result=1
        fi
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Export/import check failed; logs and state retained at $scratch" >&2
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
status() {
    local code=0
    "$@" >/dev/null 2>&1 || code=$?
    echo "$code"
}
json_field() {
    python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(eval(sys.argv[2]))' "$1" "$2"
}
wait_for_portal() {
    local machine=$1 attempt
    for ((attempt = 0; attempt < 240; attempt++)); do
        if "$scratch/mach" -m "$machine" true >"$scratch/portal-$machine.log" 2>&1; then
            return 0
        fi
        sleep 1
    done
    cat "$scratch/portal-$machine.log" >&2
    fail "$machine did not become ready"
}

export MACH_HOME="$scratch/state"
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38123}
export MACH_PROXY_ADDRESS=${MACH_PROXY_ADDRESS:-127.0.0.1:38124}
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
pass "private controller ready with Rosetta disabled"

disk="$scratch/out/disk.raw"
mkdir "$scratch/out"
"$ctl" vm create debian --name "$source_machine" --cpus 2 --memory 2048 --disk 4 >/dev/null
"$ctl" vm start "$source_machine" >/dev/null
wait_for_portal "$source_machine"
"$portal" -m "$source_machine" -u root sh -c 'echo MARK > /root/mach-export-marker && sync'
"$ctl" vm inspect "$source_machine" --json >"$scratch/source-inspect.json"
"$ctl" vm stop "$source_machine"
pass "created and booted Debian VM; marker survived a clean stop"

"$ctl" vm start "$source_machine" >/dev/null
wait_for_portal "$source_machine"
running_code=$(status "$ctl" vm export "$source_machine" "$disk")
[[ $running_code -eq 4 ]] || fail "running export returned $running_code, want 4"
[[ ! -e $disk && ! -e $disk.mach-meta ]] || fail "running export created a destination"
"$ctl" vm stop "$source_machine"
pass "export while running refused with exit 4 and no destination"

"$ctl" vm export "$source_machine" "$disk" >/dev/null
[[ -f $disk && -f $disk.mach-meta ]] || fail "export disk or metadata is missing"
python3 - "$scratch/source-inspect.json" "$disk.mach-meta" <<'PY' || fail "export metadata does not match the VM"
import json
import sys

machine = json.load(open(sys.argv[1]))["machine"]
metadata = json.load(open(sys.argv[2]))
assert metadata["schema"] == 1, metadata
assert metadata["cpus"] == machine["cpus"], (metadata, machine)
assert metadata["memory_mib"] == int(machine["memory_mib"]), (metadata, machine)
assert metadata["disk_gib"] == int(machine["disk_gib"]), (metadata, machine)
PY
export_digest=$(shasum -a 256 "$disk" | awk '{print $1}')
second_export_code=$(status "$ctl" vm export "$source_machine" "$disk")
[[ $second_export_code -eq 4 ]] || fail "duplicate export returned $second_export_code, want 4"
pass "export wrote disk and schema-1 metadata; duplicate destination returned exit 4"

relative_import_code=$(status "$ctl" vm import relative.raw "$imported_machine")
[[ $relative_import_code -eq 2 ]] || fail "relative import returned $relative_import_code, want 2"
"$ctl" vm import "$disk" "$imported_machine" >/dev/null
source_id=$(json_field "$scratch/source-inspect.json" 'd["machine"]["id"]')
"$ctl" vm inspect "$imported_machine" --json >"$scratch/imported-inspect.json"
imported_id=$(json_field "$scratch/imported-inspect.json" 'd["machine"]["id"]')
[[ $source_id != "$imported_id" ]] || fail "import reused the source machine ID"
[[ $(shasum -a 256 "$disk" | awk '{print $1}') == "$export_digest" ]] || fail "import changed the source disk"
existing_name_code=$(status "$ctl" vm import "$disk" "$source_machine")
[[ $existing_name_code -eq 4 ]] || fail "existing-name import returned $existing_name_code, want 4"
pass "import created a new machine ID; relative path returned 2, existing name returned 4, source stayed unchanged"

"$ctl" vm start "$imported_machine" >/dev/null
wait_for_portal "$imported_machine"
[[ $("$portal" -m "$imported_machine" -u root cat /root/mach-export-marker) == MARK ]] || fail "imported VM lost the marker"
pass "imported Debian VM booted and retained the marker"
