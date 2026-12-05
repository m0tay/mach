#!/usr/bin/env bash
# Live check of Apple container integration through a private Go controller:
# container.mach.local DNS domain, container name resolution and (opt-in)
# clusters. Needs a terminal: Apple's dns create/delete use sudo.
# Set MACH_TEST_APPLE_CLUSTER=1 to also create and delete a cluster.
set -euo pipefail

CONTAINER_BIN=${CONTAINER_BIN:-/usr/local/bin/container}
domain=container.mach.local
if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go Apple container live check requires Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run the Go Apple container live check as a standard user on macOS 26 or newer" >&2
    exit 5
fi
if [[ ! -t 0 ]]; then
    echo "Run this from a terminal: container system dns create/delete need sudo." >&2
    exit 5
fi
if [[ ! -x $CONTAINER_BIN ]]; then
    echo "Apple container CLI not found: $CONTAINER_BIN" >&2
    exit 5
fi

# Whether the domain exists. Fails (rather than guessing) if the listing is unreadable.
domain_listed() {
    local listing
    listing=$("$CONTAINER_BIN" system dns list --format json) || return 2
    python3 -c 'import json,sys; sys.exit(0 if sys.argv[1] in json.load(sys.stdin) else 1)' "$domain" <<<"$listing"
}

service_running() {
    "$CONTAINER_BIN" system status --format json 2>/dev/null |
        python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin).get("status") == "running" else 1)' 2>/dev/null
}

service_was_running=0
if service_running; then service_was_running=1; fi
if (( service_was_running )); then
    if domain_listed; then
        echo "$domain already exists; refusing to touch an existing domain. Delete it yourself and retry." >&2
        exit 5
    else
        rc=$?
        if (( rc != 1 )); then echo "could not list Apple container DNS domains" >&2; exit 5; fi
    fi
fi
# If the service is stopped the domain list cannot be read; it is checked
# again after we start the service, before anything is created.

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /tmp/mach-go-apple.XXXXXX)
test_id="mach-go-apple-$$"
cname="$test_id"
cluster="$test_id-cluster"
image=docker.io/library/alpine:3.20
controller_pid=
domain_created=0
config_path="$HOME/.config/container/config.toml"
config_dir=${config_path%/*}
config_dir_existed=0
config_backup=
config_touched=0
service_started=0
container_created=0
cluster_created=0
# Record the user's Apple container config so the trap restores it exactly.
if [[ -d $config_dir ]]; then config_dir_existed=1; fi
if [[ -e $config_path ]]; then
    config_backup=$(mktemp /tmp/mach-go-apple-config.XXXXXX)
    cp -p "$config_path" "$config_backup"
fi

cleanup() {
    local result=$?
    trap - EXIT
    set +e
    if [[ -n $controller_pid && $result -ne 0 ]]; then
        "$scratch/machctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1
        "$scratch/machctl" container doctor --json >"$scratch/doctor-at-failure.json" 2>&1
    fi
    if (( cluster_created )); then
        "$CONTAINER_BIN" cluster delete --name "$cluster" >/dev/null 2>&1
    fi
    if (( container_created )); then
        "$CONTAINER_BIN" stop "$cname" >/dev/null 2>&1
        "$CONTAINER_BIN" rm "$cname" >/dev/null 2>&1
    fi
    if (( domain_created )); then
        echo "Deleting DNS domain $domain; enter your sudo password if prompted."
        sudo "$CONTAINER_BIN" system dns delete "$domain"
    fi
    if (( config_touched )); then
        # Restore the user's config.toml byte for byte, or remove what we created.
        if [[ -n $config_backup ]]; then
            cp -p "$config_backup" "$config_path"
        else
            rm -f "$config_path"
            (( config_dir_existed )) || rmdir "$config_dir" 2>/dev/null
        fi
    fi
    if (( service_started )); then
        if [[ -n $controller_pid ]]; then
            "$scratch/machctl" container stop >/dev/null 2>&1
        else
            "$CONTAINER_BIN" system stop >/dev/null 2>&1
        fi
    elif (( service_was_running && config_touched )); then
        # Restart so the running service reads the restored configuration.
        "$CONTAINER_BIN" system stop >/dev/null 2>&1
        "$CONTAINER_BIN" system start --enable-kernel-install --timeout 45 >/dev/null 2>&1
    fi
    if [[ -n $controller_pid ]]; then
        kill -TERM "$controller_pid" 2>/dev/null
        wait "$controller_pid" || result=1
    fi
    if (( domain_created )) && domain_listed; then
        echo "FAIL: DNS domain $domain is STILL PRESENT. Remove it with:  sudo $CONTAINER_BIN system dns delete $domain" >&2
        result=1
    fi
    if "$CONTAINER_BIN" inspect "$cname" >/dev/null 2>&1 && (( container_created )); then
        echo "FAIL: container $cname is STILL PRESENT. Remove it with:  $CONTAINER_BIN rm -f $cname" >&2
        result=1
    fi
    if (( cluster_created )) && "$CONTAINER_BIN" cluster list --quiet 2>/dev/null | grep -qx "$cluster"; then
        echo "FAIL: cluster $cluster is STILL PRESENT. Remove it with:  $CONTAINER_BIN cluster delete --name $cluster" >&2
        result=1
    fi
    if (( config_touched )); then
        if [[ -n $config_backup ]]; then
            cmp -s "$config_backup" "$config_path" || { echo "FAIL: $config_path differs from its original; original kept at $config_backup" >&2; result=1; config_backup_keep=1; }
        elif [[ -e $config_path ]]; then
            echo "FAIL: $config_path was created by this check and is STILL PRESENT" >&2
            result=1
        fi
    fi
    if [[ -n $config_backup && -z ${config_backup_keep:-} ]]; then rm -f "$config_backup"; fi
    if (( service_started )) && service_running; then
        echo "FAIL: Apple container service was started by this check and is STILL RUNNING. Stop it with:  $CONTAINER_BIN system stop" >&2
        result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Apple container check failed; logs and state retained at $scratch" >&2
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
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38150}
export MACH_PROXY_ADDRESS=${MACH_PROXY_ADDRESS:-127.0.0.1:38151}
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

# engine_field NAME: a field of the "engine" object from JSON on stdin.
engine_field() {
    python3 -c 'import json,sys; e=json.load(sys.stdin)["engine"]; print(e.get(sys.argv[1], ""))' "$1"
}

# Before: service state is reported.
status_json=$("$ctl" container status --json)
state=$(engine_field state <<<"$status_json")
if (( service_was_running )); then
    [[ $state == running ]] || fail "container status reports '$state' but the service is running: $status_json"
else
    [[ $state == stopped ]] || fail "container status reports '$state' but the service is stopped: $status_json"
fi
pass "container status reports $state"

# Start the service through Mach if it was stopped.
if (( ! service_was_running )); then
    "$ctl" container start
    service_started=1
    service_running || fail "machctl container start did not leave the service running"
    if domain_listed; then
        fail "$domain already exists; refusing to touch an existing domain"
    fi
    pass "service started through machctl container start"
fi

# Before: missing domain is diagnosed.
doctor_json=$("$ctl" container doctor --json)
diagnostic=$(engine_field diagnostic <<<"$doctor_json")
[[ $diagnostic == *"$domain"*"not configured"* ]] || fail "doctor did not diagnose missing $domain: $doctor_json"
pass "doctor diagnoses missing $domain"

# Enable host DNS for the domain: config.toml default plus the Apple domain.
echo "Enabling $domain; enter your sudo password if prompted."
config_touched=1
domain_created=1
"$ctl" container dns enable
domain_listed || fail "$domain not listed after container dns enable"
grep -Eq "^domain *= *\"$domain\"" "$config_path" || fail "$config_path lacks [dns] domain after container dns enable"
service_running || fail "Apple container service is not running after container dns enable"
doctor_json=$("$ctl" container doctor --json)
diagnostic=$(engine_field diagnostic <<<"$doctor_json")
[[ -z $diagnostic ]] || fail "doctor reports a problem after container dns enable: $doctor_json"
"$ctl" container dns enable >/dev/null || fail "container dns enable is not idempotent"
pass "doctor reports $domain configured and default"

# A container resolves as NAME.container.mach.local.
"$CONTAINER_BIN" run -d --name "$cname" "$image" sleep 600 >/dev/null
container_created=1
want_ip=
for ((attempt = 0; attempt < 30; attempt++)); do
    # Collect every ipv4Address (CIDR stripped) under the entry for this container.
    want_ip=$("$CONTAINER_BIN" list --format json 2>/dev/null | python3 -c '
import json, sys
name = sys.argv[1]
def walk(o):
    if isinstance(o, dict):
        for k, v in o.items():
            if k in ("ipv4Address", "ipAddress") and isinstance(v, str):
                yield v.split("/")[0]
            else:
                yield from walk(v)
    elif isinstance(o, list):
        for v in o:
            yield from walk(v)
for entry in json.load(sys.stdin):
    if entry.get("configuration", {}).get("id", entry.get("id")) == name:
        print(next(walk(entry), ""))
' "$cname" 2>/dev/null) || want_ip=
    [[ -n $want_ip ]] && break
    sleep 1
done
[[ -n $want_ip ]] || fail "no address for container $cname in 'container list --format json'"
pass "container $cname running at $want_ip"

resolved=
for ((attempt = 0; attempt < 15; attempt++)); do
    resolved=$(dscacheutil -q host -a name "$cname.$domain" | awk '$1 == "ip_address:" {print $2; exit}')
    [[ $resolved == "$want_ip" ]] && break
    sleep 1
done
[[ $resolved == "$want_ip" ]] || fail "$cname.$domain resolved to '${resolved:-nothing}', expected $want_ip"
pass "$cname.$domain resolves to $want_ip through the system resolver"

# Clusters (opt-in; this pulls a node image and starts a Kubernetes node VM).
if [[ ${MACH_TEST_APPLE_CLUSTER:-0} == 1 ]]; then
    cluster_created=1
    "$CONTAINER_BIN" cluster create --name "$cluster" --shared-image-store
    doctor_json=$("$ctl" container doctor --json)
    state=$(python3 -c 'import json,sys; print(next((c.get("state","") for c in json.load(sys.stdin)["engine"].get("clusters", []) if c.get("id") == sys.argv[1]), "missing"))' "$cluster" <<<"$doctor_json")
    [[ $state != missing && -n $state ]] || fail "doctor does not list cluster $cluster: $doctor_json"
    pass "doctor lists cluster $cluster in state $state"
    "$CONTAINER_BIN" cluster delete --name "$cluster"
    cluster_created=0
    doctor_json=$("$ctl" container doctor --json)
    python3 -c 'import json,sys; assert all(c.get("id") != sys.argv[1] for c in json.load(sys.stdin)["engine"].get("clusters", []))' "$cluster" <<<"$doctor_json" ||
        fail "doctor still lists cluster $cluster after delete: $doctor_json"
    pass "cluster $cluster deleted"
else
    echo "SKIP: cluster check (set MACH_TEST_APPLE_CLUSTER=1)"
fi

pass "Apple container live check complete"
