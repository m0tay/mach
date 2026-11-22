#!/usr/bin/env bash
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go migration checks require Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run Go migration checks as a standard user on macOS 26 or newer" >&2
    exit 5
fi
if [[ $# -ne 1 || ! -f $1/disk.raw ]]; then
    echo "Usage: test_go_migration.sh STOPPED_RUST_MACHINE_DIRECTORY" >&2
    exit 2
fi
source_dir=$(cd "$1" && pwd -P)
source_disk="$source_dir/disk.raw"
if [[ -f $source_dir/machine.yaml ]]; then
    descriptor=machine.yaml
elif [[ -f $source_dir/machine.json ]]; then
    descriptor=machine.json
else
    echo "Expected a Rust machine.yaml or machine.json descriptor" >&2
    exit 2
fi

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /tmp/mach-go-migrate.XXXXXX)
controller_pid=
cleanup() {
    local result=$?
    trap - EXIT
    if [[ -n $controller_pid ]]; then
        kill -TERM "$controller_pid" 2>/dev/null || true
        wait "$controller_pid" || result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Migration logs and the cloned fixture are retained at $scratch" >&2
    fi
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

export MACH_HOME="$scratch/state"
destination="$MACH_HOME/machines/legacy-fixture"
mkdir -p "$destination"
cp "$source_dir/$descriptor" "$destination/$descriptor"
if [[ -f $source_dir/efi_vars.bin ]]; then
    cp "$source_dir/efi_vars.bin" "$destination/efi_vars.bin"
fi
python3 - "$source_disk" "$destination/disk.raw" <<'PY'
import ctypes
import os
import sys

source, destination = map(os.fsencode, sys.argv[1:])
clonefile = ctypes.CDLL(None, use_errno=True).clonefile
clonefile.argtypes = (ctypes.c_char_p, ctypes.c_char_p, ctypes.c_uint)
clonefile.restype = ctypes.c_int
if clonefile(source, destination, 0) != 0:
    raise OSError(ctypes.get_errno(), "APFS clonefile failed (source and scratch must share a volume)")
if os.path.samefile(source, destination):
    raise RuntimeError("fixture disk must have a distinct inode")
PY

cat >"$MACH_HOME/config.yaml" <<'YAML'
default_memory_mb: 3072
default_disk_gb: 25
docker:
  enabled: true
  autostart: false
k8s:
  auto_start: false
YAML
cp "$MACH_HOME/config.yaml" "$scratch/original-config.yaml"
digest() {
    shasum -a 256 "$1" | awk '{print $1}'
}
source_before=$(digest "$source_disk")
clone_before=$(digest "$destination/disk.raw")
[[ $source_before == "$clone_before" ]]
descriptor_before=$(digest "$destination/$descriptor")

CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
codesign --force --entitlements entitlements.plist --sign - "$scratch/machd"
codesign --verify "$scratch/machd"
ln -s machd "$scratch/machctl"
ctl="$scratch/machctl"
"$scratch/machd" >"$scratch/controller.log" 2>&1 &
controller_pid=$!
for ((attempt = 0; attempt < 100; attempt++)); do
    if [[ -S $MACH_HOME/run/machd.sock ]]; then
        break
    fi
    kill -0 "$controller_pid"
    sleep 0.1
done

"$ctl" vm ls --system --json >"$scratch/before.json"
python3 - "$scratch/before.json" <<'PYTHON'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as file:
    machines = json.load(file)["machines"]
if len(machines) != 1 or not machines[0]["id"]:
    raise RuntimeError("expected the cloned Rust machine in the controller inventory")
PYTHON
"$ctl" system migrate >"$scratch/migrate.log"
grep -Fq 'Configuration uses schema 2' "$scratch/migrate.log"
"$ctl" vm ls --system --json >"$scratch/migrated.json"
cmp "$scratch/before.json" "$scratch/migrated.json"
cmp "$scratch/original-config.yaml" "$MACH_HOME"/metadata-backup-*/config.yaml
"$ctl" system migrate --rollback >"$scratch/rollback.log"
grep -Fq 'Configuration uses schema 1' "$scratch/rollback.log"
cmp "$scratch/original-config.yaml" "$MACH_HOME/config.yaml"
"$ctl" vm ls --system --json >"$scratch/restored.json"
cmp "$scratch/before.json" "$scratch/restored.json"
[[ $(digest "$source_disk") == "$source_before" ]]
[[ $(digest "$destination/disk.raw") == "$clone_before" ]]
[[ $(digest "$destination/$descriptor") == "$descriptor_before" ]]
echo "Migration and rollback preserved the cloned Rust VM and its inventory"
