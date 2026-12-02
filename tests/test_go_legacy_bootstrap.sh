#!/usr/bin/env bash
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go legacy bootstrap checks require Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run Go legacy bootstrap checks as a standard user on macOS 26 or newer" >&2
    exit 5
fi

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /tmp/mach-go-legacy.XXXXXX)
controller_pid=
cleanup() {
    local result=$?
    trap - EXIT
    if [[ -n $controller_pid ]]; then
        if [[ $result -ne 0 ]]; then
            "$scratch/machctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1 || true
        fi
        kill -TERM "$controller_pid" 2>/dev/null || true
        wait "$controller_pid" || result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Legacy bootstrap logs and task-owned fixture retained at $scratch" >&2
        if [[ -f $scratch/controller.log ]]; then
            tail -n 30 "$scratch/controller.log" >&2 || true
        fi
    fi
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

export MACH_HOME="$scratch/state"
mkdir -m 700 "$MACH_HOME"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$scratch/mach-agent" ./cmd/mach-agent
codesign --force --entitlements entitlements.plist --sign - "$scratch/machd"
codesign --verify "$scratch/machd"
ln -s machd "$scratch/machctl"
ln -s machd "$scratch/mach"
ctl="$scratch/machctl"
portal="$scratch/mach"

mkdir -m 700 "$MACH_HOME/ssh"
ssh-keygen -q -t ed25519 -f "$MACH_HOME/ssh/id_ed25519" -N '' -C mach@macos
chmod 600 "$MACH_HOME/ssh/id_ed25519" "$MACH_HOME/ssh/id_ed25519.pub"

"$scratch/machd" --fixture-workers >>"$scratch/controller.log" 2>&1 &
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

machine=go-legacy-debian
"$ctl" vm create debian --name "$machine" --isolated
machine_json=$("$ctl" vm inspect "$machine" --json)
machine_id=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["machine"]["id"])' <<<"$machine_json")
machine_dir="$MACH_HOME/machines/$machine"

# Replace the unbooted Go seed with a Rust-style SSH-only seed. The disk is
# still the pristine official Debian image and contains no Mach guest agent.
rm -f "$machine_dir/cidata.iso" "$machine_dir/mach-agent-instance" "$machine_dir/mach-share-users"
seed_source=$(mktemp -d "$scratch/cidata.XXXXXX")
public_key=$(cat "$MACH_HOME/ssh/id_ed25519.pub")
printf 'instance-id: %s\nlocal-hostname: %s\n' "$machine_id" "$machine" >"$seed_source/meta-data"
printf '%s\n' '#cloud-config' \
    'bootcmd:' \
    '  - mkdir -p /etc/systemd/network' \
    "  - printf '[Match]\\nName=e*\\n\\n[Network]\\nDHCP=ipv4\\n\\n[DHCPv4]\\nClientIdentifier=mac\\n' > /etc/systemd/network/99-mach-mac.network" \
    'users:' \
    '  - name: root' \
    '    shell: /bin/bash' \
    '    ssh_authorized_keys:' \
    "      - $public_key" \
    'disable_root: false' \
    'ssh_pwauth: false' \
    'runcmd:' \
    '  - systemctl restart ssh || systemctl restart sshd' >"$seed_source/user-data"
printf '%s\n' \
    'version: 2' \
    'ethernets:' \
    '  legacy:' \
    '    match:' \
    '      name: "e*"' \
    '    dhcp4: true' \
    '    dhcp-identifier: mac' >"$seed_source/network-config"
/usr/bin/hdiutil makehybrid -iso -joliet -default-volume-name cidata -o "$machine_dir/cidata.iso" "$seed_source" >/dev/null

host_user=$(id -un)
guest=("$portal" -m "$machine" -C "/home/$host_user")
expect() {
    local expected=$1 actual
    shift
    actual=$("$@")
    if [[ $actual != "$expected" ]]; then
        printf 'Expected %q, got %q from %s\n' "$expected" "$actual" "$*" >&2
        return 1
    fi
}

expect "$host_user" "${guest[@]}" id -un
expect "$(id -u)" "${guest[@]}" id -u
expect "$(id -g)" "${guest[@]}" id -g
test ! -e "$machine_dir/mach-agent-instance"
expect "$machine_id" cat "$machine_dir/mach-legacy-agent"
expect 'Legacy guest agent bootstrap' cat "$MACH_HOME/migration-rollback-blocked"
token="legacy-persistence-$machine_id"
expect "$token" "${guest[@]}" sh -c "printf '%s' '$token' > legacy-token && cat legacy-token"
"$portal" -m "$machine" -u root -C / systemctl disable --now ssh.service >/dev/null
"$ctl" vm stop "$machine"
"$ctl" vm start "$machine"
expect "$host_user" "${guest[@]}" id -un
expect "$token" "${guest[@]}" cat legacy-token
"$ctl" vm stop "$machine"
"$ctl" system logs --json >"$scratch/controller-events.jsonl"
python3 - "$scratch/controller-events.jsonl" <<'PY'
import json
import sys

events = [json.loads(line) for line in open(sys.argv[1], encoding="utf-8") if line.strip()]
bootstraps = [event for event in events if event.get("kind") == "worker.bootstrap"]
if len(bootstraps) != 1:
    raise RuntimeError(f"expected exactly one SSH bootstrap event, got {len(bootstraps)}")
failures = [event for event in events if event.get("kind") == "worker.bootstrap_failed"]
if failures:
    raise RuntimeError(f"unexpected bootstrap failure events: {failures}")
PY
"$ctl" vm rm "$machine"
