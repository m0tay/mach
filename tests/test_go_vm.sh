#!/usr/bin/env bash
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go VM live tests require Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run Go VM live tests as a standard user on macOS 26 or newer" >&2
    exit 5
fi

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /tmp/mach-go-vm.XXXXXX)
controller_pid=
vmnet_probe_pid=
isolated_only=${MACH_GO_ISOLATED_ONLY:-0}
test_rosetta=${MACH_GO_TEST_ROSETTA:-0}
host_share_fixture=
cleanup() {
    local result=$?
    trap - EXIT
    if [[ -n $vmnet_probe_pid ]]; then
        kill -TERM "$vmnet_probe_pid" 2>/dev/null || true
        wait "$vmnet_probe_pid" 2>/dev/null || true
        vmnet_probe_pid=
    fi
    if [[ -n $controller_pid ]]; then
        if [[ $result -ne 0 ]]; then
            "$scratch/machctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1 || true
        fi
        kill -TERM "$controller_pid" 2>/dev/null || true
        wait "$controller_pid" || result=1
    fi
    if [[ -n $host_share_fixture && -d $host_share_fixture ]]; then
        find "$host_share_fixture" -xdev -depth -delete || result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Test state and logs retained at $scratch" >&2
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
mkdir "$MACH_HOME"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$scratch/mach-agent" ./cmd/mach-agent
if [[ $test_rosetta == 1 ]]; then
    if [[ $isolated_only == 1 ]]; then
        echo "Rosetta live checks require a non-isolated guest" >&2
        exit 2
    fi
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$scratch/mach-agent-amd64" ./cmd/mach-agent
fi
signing_identity=${MACH_GO_SIGNING_IDENTITY:--}
signing_entitlements=${MACH_GO_ENTITLEMENTS:-entitlements.plist}
if [[ $isolated_only != 1 && -n ${MACH_VMNET_SUBNET:-}${MACH_VMNET_GUEST_IP:-}${MACH_VMNET_TCP_PORT:-}${MACH_VMNET_UDP_PORT:-} ]]; then
    if [[ $signing_identity == - ]] || ! /usr/libexec/PlistBuddy -c 'Print :com.apple.vm.networking' "$signing_entitlements" 2>/dev/null | grep -Fxq true; then
        echo "vmnet live checks require MACH_GO_SIGNING_IDENTITY and MACH_GO_ENTITLEMENTS with the Apple-approved com.apple.vm.networking entitlement" >&2
        exit 2
    fi
fi
codesign --force --entitlements "$signing_entitlements" --sign "$signing_identity" "$scratch/machd"
codesign --verify "$scratch/machd"
ln -s machd "$scratch/machctl"
ln -s machd "$scratch/mach"
ctl="$scratch/machctl"
portal="$scratch/mach"

start_controller() {
    local attempt
    "$scratch/machd" >>"$scratch/controller.log" 2>&1 &
    controller_pid=$!
    for ((attempt = 0; attempt < 100; attempt++)); do
        # A deliberately killed controller can leave its socket pathname
        # behind briefly. Readiness requires a successful RPC, not just the
        # presence of that stale filesystem entry.
        if [[ -S $MACH_HOME/run/machd.sock ]] && "$ctl" system status >/dev/null 2>&1; then
            return
        fi
        kill -0 "$controller_pid"
        sleep 0.1
    done
    echo "Timed out waiting for the production-mode controller" >&2
    return 1
}
start_controller
if [[ $isolated_only == 1 ]]; then
    "$ctl" config set rosetta false >/dev/null
fi

recover_controller() {
    local machine=$1 attempt code
    kill -KILL "$controller_pid"
    wait "$controller_pid" || true
    controller_pid=
    start_controller
    for ((attempt = 0; attempt < 120; attempt++)); do
        code=0
        "$ctl" vm start "$machine" >"$scratch/recovery.log" 2>&1 || code=$?
        if [[ $code -eq 0 ]]; then
            return
        fi
        if [[ $code -ne 4 ]] || ! grep -Fq 'a worker still holds the VM disk lease' "$scratch/recovery.log"; then
            cat "$scratch/recovery.log" >&2
            return 1
        fi
        sleep 0.25
    done
    echo "Previous VM worker did not release the disk lease" >&2
    return 1
}

expect() {
    local expected=$1 actual
    shift
    actual=$("$@")
    if [[ $actual != "$expected" ]]; then
        printf 'Expected %q, got %q from %s\n' "$expected" "$actual" "$*" >&2
        return 1
    fi
}

verify_rosetta() {
    local machine=$1 output
    local remote=/tmp/mach-agent-amd64
    "$ctl" vm upload "$machine" "$remote" <"$scratch/mach-agent-amd64"
    "$portal" -m "$machine" -C / -u root chmod 0755 "$remote"
    output=$("$portal" -m "$machine" -C / "$remote" --version)
    [[ $output == "mach-agent "* ]]
}

host_user=$(id -un)
host_uid=$(id -u)
host_gid=$(id -g)
distros=${MACH_GO_DISTROS:-"debian ubuntu"}
for distro in $distros; do
	case $distro in
		debian|ubuntu) ;;
		*) echo "Unsupported MACH_GO_DISTROS entry: $distro" >&2; exit 2 ;;
	esac
    machine="go-live-$distro"
    echo "Testing $machine"
    options=()
    if [[ $isolated_only == 1 || $distro == ubuntu ]]; then
        options+=(--isolated)
    fi
    # Bash 3.2 treats an empty array as unset with nounset.
    "$ctl" vm create "$distro" --name "$machine" ${options[@]+"${options[@]}"}
    guest=("$portal" -m "$machine" -C "/home/$host_user")
    expect "$host_user" "${guest[@]}" id -un
    expect "$host_uid" "${guest[@]}" id -u
    expect "$host_gid" "${guest[@]}" id -g
    if [[ $test_rosetta == 1 && $distro == debian ]]; then
        verify_rosetta "$machine"
    fi
    if [[ $isolated_only != 1 && $distro == debian ]]; then
		"${guest[@]}" sh -c 'ip -4 route show default | grep -q "^default "'
		"${guest[@]}" sh -c 'ip -o -4 addr show scope global | grep -q " inet "'
		"$ctl" vm inspect "$machine" --json | python3 -c 'import ipaddress,json,sys; ipaddress.IPv4Address(json.load(sys.stdin)["machine"]["ip_address"])'
        "${guest[@]}" mountpoint -q /Users
        host_share_fixture=$(mktemp -d "$PWD/.mach-go-virtiofs.XXXXXX")
        host_share_token="virtiofs-$machine-$$"
        printf '%s' "$host_share_token" >"$host_share_fixture/host-token"
        shared_guest=("$portal" -m "$machine" -C "$host_share_fixture")
        expect "$host_share_fixture" "${shared_guest[@]}" pwd -P
        expect "$host_share_token" "${shared_guest[@]}" cat host-token
        printf '%s' "$host_share_token" | "${shared_guest[@]}" sh -c 'cat > guest-token'
        expect "$host_share_token" cat "$host_share_fixture/guest-token"
        find "$host_share_fixture" -xdev -depth -delete
        host_share_fixture=
    else
        mount_status=0
        "${guest[@]}" sh -c 'test -e /Users || exit 32; exec mountpoint -q /Users' || mount_status=$?
        [[ $mount_status -eq 32 ]]
    fi
    guest_status=0
    "${guest[@]}" sh -c 'exit 42' || guest_status=$?
    expect 42 printf '%s' "$guest_status"
    printf '%s\n' "$machine" | "${guest[@]}" sh -c 'cat > mach-live-token'
    transfer_path=/tmp/mach-live-transfer
    printf '\000%s\377' "$machine" >"$scratch/transfer.in"
    "$ctl" vm upload "$machine" "$transfer_path" <"$scratch/transfer.in"
    "$ctl" vm download "$machine" "$transfer_path" >"$scratch/transfer.out"
    cmp "$scratch/transfer.in" "$scratch/transfer.out"
    test -s "$MACH_HOME/machines/$machine/efi_vars.bin"
    "$ctl" vm restart "$machine"
    expect "$machine" "${guest[@]}" cat mach-live-token
    if [[ $test_rosetta == 1 && $distro == debian ]]; then
        verify_rosetta "$machine"
    fi
    if [[ $distro == debian ]]; then
        echo "Testing controller crash recovery"
        old_boot=$("${guest[@]}" cat /proc/sys/kernel/random/boot_id)
        recover_controller "$machine"
        new_boot=$("${guest[@]}" cat /proc/sys/kernel/random/boot_id)
        if [[ -z $new_boot || $new_boot == "$old_boot" ]]; then
            echo "Expected a fresh guest kernel after controller crash" >&2
            exit 1
        fi
        expect "$machine" "${guest[@]}" cat mach-live-token
    fi
    "$ctl" vm stop "$machine"
    "$ctl" vm logs "$machine" >"$scratch/$machine.log"
    if [[ $distro == debian ]]; then
        source_id=$("$ctl" vm inspect "$machine" --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["machine"]["id"])')
        source_efi=$(shasum -a 256 "$MACH_HOME/machines/$machine/efi_vars.bin" | awk '{print $1}')
        clone="$machine-clone"
        "$ctl" vm clone "$machine" "$clone"
        clone_id=$("$ctl" vm inspect "$clone" --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["machine"]["id"])')
        if [[ -z $clone_id || $clone_id == "$source_id" ]]; then
            echo "Cloned machine has no independent identity" >&2
            exit 1
        fi
        clone_guest=("$portal" -m "$clone" -C "/home/$host_user")
        expect "$machine" "${clone_guest[@]}" cat mach-live-token
        expect "$clone_id" "${clone_guest[@]}" -u root cat /var/lib/mach/agent-provisioned
        clone_efi=$(shasum -a 256 "$MACH_HOME/machines/$clone/efi_vars.bin" | awk '{print $1}')
        if [[ -z $clone_efi || $clone_efi == "$source_efi" ]]; then
            echo "Cloned machine did not receive independent EFI state" >&2
            exit 1
        fi
        printf '%s\n' "$clone_id" | "${clone_guest[@]}" sh -c 'cat > clone-only-token'
        "$ctl" vm restart "$clone"
        expect "$clone_id" "${clone_guest[@]}" cat clone-only-token
        expect "$machine" "${guest[@]}" cat mach-live-token
        if "${guest[@]}" test -e clone-only-token; then
            echo "Clone-only guest data leaked into the source disk" >&2
            exit 1
        fi
        expect "$source_id" "${guest[@]}" -u root cat /var/lib/mach/agent-provisioned
        "$ctl" vm stop "$machine"
        "$ctl" vm stop "$clone"
        "$ctl" vm rm "$clone"
    fi
    "$ctl" vm rm "$machine"
done

echo "Testing disposable Debian VMs"
"$ctl" vm run --rm debian -- sh -c 'printf ephemeral > mach-ephemeral-token'
expect "$host_user" "$ctl" vm run --rm debian -- sh -c 'test ! -e mach-ephemeral-token && id -un'
scratch_remains=$(find "$MACH_HOME/run" -type d -name 'ephemeral-*' -print)
expect "" printf '%s' "$scratch_remains"


run_vmnet_checks() {
    local machine=go-live-vmnet
    local probe=tests/fixtures/go-vm/forward_probe.py
    local guest_probe=/tmp/mach-forward-probe.py
    local host=${MACH_VMNET_PROBE_HOST:-127.0.0.1}
    local token attempt
    token=$(python3 -c 'import secrets; print(secrets.token_hex(16))')

    "$ctl" vm create debian --name "$machine" --vmnet "$MACH_VMNET_SUBNET" "$MACH_VMNET_GUEST_IP" \
        --vmnet-shared --vmnet-forward "$MACH_VMNET_TCP_PORT:18080/tcp" \
        --vmnet-forward "$MACH_VMNET_UDP_PORT:18081/udp"
    "$ctl" vm upload "$machine" "$guest_probe" <"$probe"

    for attempt in first restart; do
        "$portal" -m "$machine" -C / -u root sh -c '
            script=$1
            shift
            i=0
            while [ "$i" -lt 40 ]; do
                if ip -o -4 address | grep -F " $1/"; then
                    exec python3 "$script" serve "$@"
                fi
                i=$((i + 1))
                sleep 0.25
            done
            echo "Reserved guest address did not appear" >&2
            ip -o address >&2 || true
            ip route >&2 || true
            networkctl status --no-pager >&2 || true
            exit 1
        ' \
            vmnet-probe "$guest_probe" "$MACH_VMNET_GUEST_IP" 18080 18081 "$token" >"$scratch/vmnet-$attempt.log" 2>&1 &
        vmnet_probe_pid=$!
        # Preserve the controller's view even when the first connectivity
        # probe fails before the success-path status snapshot below.
        "$ctl" network status --json >"$scratch/vmnet-status-$attempt.json" 2>&1 || true
        python3 "$probe" probe "$MACH_VMNET_GUEST_IP" 18080 18081 "$token"
        python3 "$probe" probe "$host" "$MACH_VMNET_TCP_PORT" "$MACH_VMNET_UDP_PORT" "$token"
        if ! kill -0 "$vmnet_probe_pid" 2>/dev/null; then
            wait "$vmnet_probe_pid" || true
            vmnet_probe_pid=
            echo "Guest vmnet probe server exited unexpectedly" >&2
            cat "$scratch/vmnet-$attempt.log" >&2
            return 1
        fi
        "$ctl" network status --json >"$scratch/vmnet-status-$attempt.json"
        if [[ $attempt == first ]]; then
            "$ctl" vm restart "$machine"
        else
            "$ctl" vm stop "$machine"
        fi
        wait "$vmnet_probe_pid" || true
        vmnet_probe_pid=
    done
    "$ctl" vm rm "$machine"
}

if [[ $isolated_only != 1 && -n ${MACH_VMNET_SUBNET:-}${MACH_VMNET_GUEST_IP:-}${MACH_VMNET_TCP_PORT:-}${MACH_VMNET_UDP_PORT:-} ]]; then
    : "${MACH_VMNET_SUBNET:?Set a test-owned vmnet subnet}" \
      "${MACH_VMNET_GUEST_IP:?Set the test guest IPv4 address}" \
      "${MACH_VMNET_TCP_PORT:?Set an unused outside TCP port}" \
      "${MACH_VMNET_UDP_PORT:?Set an unused outside UDP port}"
    run_vmnet_checks
fi
