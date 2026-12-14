#!/usr/bin/env bash
# Live check of the Go CLI contract: mach (transparent portal) and machctl
# (administration) against a private foreground controller, one Debian VM and
# one clone. Needs Apple Silicon macOS 26 or newer and Virtualization.framework.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go CLI live tests require Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run Go CLI live tests as a standard user on macOS 26 or newer" >&2
    exit 5
fi

cd "$(dirname "$0")/.."
# Keep the path short: it holds the controller's unix socket.
scratch=$(mktemp -d /tmp/mach-cli.XXXXXX)
controller_pid=
machine="cli-$$"
clone="cli-$$-clone"
cleanup() {
    local result=$?
    trap - EXIT
    set +e
    if [[ -n $controller_pid ]]; then
        if [[ $result -ne 0 ]]; then
            "$scratch/machctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1
        fi
        for name in "$clone" "$machine"; do
            "$scratch/machctl" vm stop "$name" >/dev/null 2>&1
            "$scratch/machctl" vm rm "$name" >/dev/null 2>&1
        done
        kill -TERM "$controller_pid" 2>/dev/null
        wait "$controller_pid" || result=1
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "CLI check failed; logs and state retained at $scratch" >&2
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
expect() {
    local expected=$1 actual
    shift
    actual=$("$@") || fail "$* exited $?"
    [[ $actual == "$expected" ]] || fail "expected '$expected', got '$actual' from $*"
}
# status CMD...: run a command and print its exit status (never fails).
status() { local code=0; "$@" >/dev/null 2>&1 || code=$?; echo "$code"; }
json_field() { # json_field FILE PYTHON-EXPRESSION-OVER-d
    python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(eval(sys.argv[2]))' "$1" "$2"
}

export MACH_HOME="$scratch/state"
export MACH_NETWORK_SOCKET="$scratch/no-network-helper.sock"
# Task-owned listeners so a developer's real controller services are untouched.
export MACH_DNS_ADDRESS=${MACH_DNS_ADDRESS:-127.0.0.1:38121}
export MACH_PROXY_ADDRESS=${MACH_PROXY_ADDRESS:-127.0.0.1:38122}
mkdir -m 700 "$MACH_HOME"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$scratch/mach-agent" ./cmd/mach-agent
codesign --force --entitlements "${MACH_GO_ENTITLEMENTS:-entitlements.plist}" --sign "${MACH_GO_SIGNING_IDENTITY:--}" "$scratch/machd"
codesign --verify "$scratch/machd"
ln -s machd "$scratch/machctl"
ln -s machd "$scratch/mach"
ctl="$scratch/machctl"
portal="$scratch/mach"

# --- Static contract: no controller needed -------------------------------
[[ $("$portal" --version) == "mach "* ]] || fail "mach --version"
[[ $("$ctl" --version) == "machctl "* ]] || fail "machctl --version"
[[ $("$ctl" version) == "machctl "* ]] || fail "machctl version"
[[ $("$portal" --version | cut -d' ' -f2) == "$("$ctl" version | cut -d' ' -f2)" ]] || fail "mach and machctl versions differ"
pass "version output and agreement"

for flag in --help -h; do
    out=$("$portal" "$flag") || fail "mach $flag exited non-zero"
    [[ $out == "Usage: mach "* ]] || fail "mach $flag usage: $out"
done
for form in "--help" "-h" "help"; do
    out=$("$ctl" "$form") || fail "machctl $form exited non-zero"
    [[ $out == "Usage: machctl "* ]] || fail "machctl $form usage: $out"
done
out=$("$ctl" vm --help) || fail "machctl vm --help"
[[ $out == *"machctl vm create"* ]] || fail "machctl vm --help lacks vm create: $out"
pass "help exits 0 with usage"

expect 2 status "$ctl" frobnicate
expect 2 status "$ctl" vm frobnicate
expect 2 status "$ctl" vm rename old
err=$("$ctl" frobnicate 2>&1 >/dev/null || true)
[[ $err == "machctl: unknown command \"frobnicate\"; run 'machctl help'" ]] || fail "unknown command diagnostic: $err"
err=$("$ctl" vm frobnicate 2>&1 >/dev/null || true)
[[ $err == "machctl vm: unknown command \"frobnicate\"; run 'machctl help vm'" ]] || fail "unknown verb diagnostic: $err"
err=$("$ctl" vm create debian --vmnet 10.0.0.0/24 10.0.0.2 2>&1 >/dev/null || true)
[[ $err == *"--vmnet flags are retired"* && $err == *"--network NAME"* ]] || fail "vmnet was not rejected up front: $err"
expect 2 status "$ctl" vm create debian --vmnet-shared
expect 2 status "$portal" --bogus
expect 2 status "$portal" -m
pass "unknown machctl subcommands and bad mach options exit 2 with usage"

skills_dir="$scratch/agent-skills"
out=$("$ctl" skill install "$skills_dir") || fail "machctl skill install exited non-zero"
[[ $out == "$skills_dir/machctl" && -s "$skills_dir/machctl/SKILL.md" ]] || fail "skill install output: $out"
err=$("$ctl" skill install "$skills_dir" 2>&1 >/dev/null) || fail "skill reinstall exited non-zero"
[[ $err == *"already up to date"* ]] || fail "skill reinstall diagnostic: $err"
printf 'edited\n' >"$skills_dir/machctl/SKILL.md"
expect 4 status "$ctl" skill install "$skills_dir"
"$ctl" skill install --force "$skills_dir" >/dev/null || fail "skill install --force"
expect 2 status "$ctl" skill install relative
pass "machctl skill install writes, keeps, and protects the agent skill"

# --- Controller ------------------------------------------------------------
"$scratch/machd" >>"$scratch/controller.log" 2>&1 &
controller_pid=$!
for ((attempt = 0; attempt < 100; attempt++)); do
    if [[ -S $MACH_HOME/run/machd.sock ]] && "$ctl" system status >/dev/null 2>&1; then
        break
    fi
    kill -0 "$controller_pid"
    sleep 0.1
done
sys_out=$("$ctl" system status)
grep -Eq '^state: +ready$' <<<"$sys_out" || fail "system status lacks state: ready"
"$ctl" system status --json | python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["version"] and d["state"], d' || fail "system status --json shape"
"$ctl" config set rosetta false >/dev/null
pass "foreground controller ready"

# --- config ---------------------------------------------------------------
expect false "$ctl" config get rosetta
"$ctl" config set rosetta true >/dev/null
expect true "$ctl" config get rosetta
"$ctl" config set rosetta false >/dev/null
expect false "$ctl" config get rosetta
grep -Eq '^rosetta +false$' <<<"$("$ctl" config list)" || fail "config list lacks rosetta"
"$ctl" config get rosetta --json | python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["entries"][0]["key"]=="rosetta", d' || fail "config get --json shape"
[[ $(status "$ctl" config get no.such.key) -ne 0 ]] || fail "unknown config key succeeded"
expect 3 status "$ctl" vm inspect no-such-vm
pass "config get/set/list and missing-resource exit code"

# --- VM lifecycle -----------------------------------------------------------
host_user=$(id -un)
"$ctl" vm create debian --name "$machine"
"$ctl" vm start "$machine" >/dev/null
# vm start returns once the worker is launched; wait for the guest agent.
for ((attempt = 0; attempt < 240; attempt++)); do
    "$scratch/mach" -m "$machine" true 2>/dev/null && break
    sleep 1
done
"$ctl" vm ls --json >"$scratch/ls.json"
[[ $(json_field "$scratch/ls.json" '[m["state"] for m in d["machines"] if m["name"]=="'"$machine"'"]') == "['running']" ]] || fail "created VM not running in vm ls --json"
ls_out=$("$ctl" vm ls)
grep -Eq '^NAME +STATE +DISTRO +CPUS +MEMORY +DISK +IP +DEFAULT$' <<<"$ls_out" || fail "vm ls header: $ls_out"
grep -Eq "^$machine +running +debian .* yes$" <<<"$ls_out" || fail "vm ls lacks a running $machine row: $ls_out"
inspect_out=$("$ctl" vm inspect "$machine")
grep -Eq '^state: +running$' <<<"$inspect_out" || fail "vm inspect lacks state: running: $inspect_out"
grep -Eq '^mac: +([0-9a-f]{2}:){5}[0-9a-f]{2}$' <<<"$inspect_out" || fail "vm inspect lacks mac: $inspect_out"
grep -Eq '^path: +/' <<<"$inspect_out" || fail "vm inspect lacks path: $inspect_out"
doctor_out=$("$ctl" system doctor)
grep -Eq '^CHECK +RESULT +DETAIL$' <<<"$doctor_out" || fail "system doctor header: $doctor_out"
# The agent can be ready before guest DHCP finishes; the controller then
# records the address shortly after, so allow it a bounded wait.
for ((attempt = 0; attempt < 60; attempt++)); do
    "$ctl" vm inspect "$machine" --json >"$scratch/inspect.json"
    [[ $(json_field "$scratch/inspect.json" 'd["machine"]["ip_address"]') != "" ]] && break
    sleep 0.5
done
python3 - "$scratch/inspect.json" "$machine" <<'PY' || fail "vm inspect --json shape"
import ipaddress, json, sys
m = json.load(open(sys.argv[1]))["machine"]
assert m["name"] == sys.argv[2] and m["distro"] == "debian" and m["state"] == "running", m
assert m["system"] is False and m["architecture"] and m["cpus"] > 0 and int(m["memory_mib"]) > 0 and int(m["disk_gib"]) > 0, m
ipaddress.IPv4Address(m["ip_address"])
PY
net_out=$("$ctl" network status)
grep -Eq "^$machine +nat +[0-9.]+ +([0-9a-f]{2}:){5}[0-9a-f]{2} +-$" <<<"$net_out" || fail "network status lacks the NAT row for $machine: $net_out"
[[ $(json_field "$scratch/inspect.json" 'd["machine"]["default_machine"]') == True ]] || fail "first VM is not the default"
pass "vm create/ls/inspect --json shape; first VM is default"

guest=("$portal" -m "$machine" -C "/home/$host_user")

# --- mach pass-through and exit codes ------------------------------------
expect "start stop list" "${guest[@]}" echo start stop list
expect "docker" "${guest[@]}" echo docker
expect "-x" "${guest[@]}" -- echo -x
expect "-x" "$portal" -m "$machine" -C / -- echo -x
expect "a  b" "${guest[@]}" echo "a  b"
expect 'A=1' "${guest[@]}" -e A=1 sh -c 'echo A=$A'
expect "$host_user" "${guest[@]}" id -un
expect "/tmp" "$portal" -m "$machine" -C /tmp pwd
expect "root" "$portal" -m "$machine" -C / -u root id -un
expect "piped" sh -c 'printf piped | "$@" cat' _ "${guest[@]}"
pass "mach passes every word after its flags to the guest unchanged"

for code in 0 1 42 255; do
    got=0
    "${guest[@]}" sh -c "exit $code" || got=$?
    [[ $got -eq $code ]] || fail "guest exit $code surfaced as $got"
done
pass "guest exit codes propagate exactly"

# --- upload/download -------------------------------------------------------
head -c 1048577 /dev/urandom >"$scratch/payload.in"
guest_path=/tmp/mach-cli-transfer
"$ctl" vm upload "$machine" "$guest_path" <"$scratch/payload.in"
"$ctl" vm download "$machine" "$guest_path" >"$scratch/payload.out"
cmp "$scratch/payload.in" "$scratch/payload.out" || fail "download differs from upload"
host_hash=$(shasum -a 256 <"$scratch/payload.in" | cut -d' ' -f1)
expect "$host_hash" sh -c '"$@" | cut -d" " -f1' _ "${guest[@]}" sha256sum "$guest_path"
expect "$host_user" "${guest[@]}" stat -c %U "$guest_path"
"${guest[@]}" test -r "$guest_path" || fail "uploaded file unreadable by the portal user"
expect 2 status "$ctl" vm upload "$machine" relative/path
pass "upload/download round-trip: hash, ownership and portal-user readability"

# --- stop, auto-start, restart --------------------------------------------
"$ctl" vm stop "$machine"
expect stopped sh -c '"$1" vm inspect "$2" --json | python3 -c "import json,sys; print(json.load(sys.stdin)[\"machine\"][\"state\"])"' _ "$ctl" "$machine"
expect "auto" "$portal" -m "$machine" -C / echo auto
expect running sh -c '"$1" vm inspect "$2" --json | python3 -c "import json,sys; print(json.load(sys.stdin)[\"machine\"][\"state\"])"' _ "$ctl" "$machine"
pass "mach auto-starts a stopped VM"

printf 'survives' | "${guest[@]}" sh -c 'cat > restart-token'
"$ctl" vm restart "$machine"
expect survives "${guest[@]}" cat restart-token
pass "vm restart preserves guest disk"

# --- clone -----------------------------------------------------------------
"$ctl" vm stop "$machine"
"$ctl" vm clone "$machine" "$clone"
"$ctl" vm start "$clone"
expect survives "$portal" -m "$clone" -C "/home/$host_user" cat restart-token
[[ $("$ctl" vm inspect "$clone" --json | python3 -c 'import json,sys; m=json.load(sys.stdin)["machine"]; print(m["name"], m["default_machine"])') == "$clone False" ]] || fail "clone name/default flag"
[[ $("$ctl" vm inspect "$machine" --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["machine"]["id"])') != $("$ctl" vm inspect "$clone" --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["machine"]["id"])') ]] || fail "clone shares the source ID"
expect 4 status "$ctl" vm clone "$machine" "$clone"
pass "clone is an independent VM with the source disk contents"

# --- rename ----------------------------------------------------------------
"$ctl" vm stop "$clone"
old_name="$clone"
renamed="$clone-renamed"
old_id=$("$ctl" vm inspect "$clone" --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["machine"]["id"])')
"$ctl" vm rename "$clone" "$renamed"
clone="$renamed"
expect 3 status "$ctl" vm inspect "$old_name"
expect 4 status "$ctl" vm rename "$clone" "$machine"
[[ $("$ctl" vm inspect "$clone" --json | python3 -c 'import json,sys; m=json.load(sys.stdin)["machine"]; print(m["name"], m["id"])') == "$clone $old_id" ]] || fail "rename name/ID"
"$ctl" vm ls --json | python3 -c 'import json,sys; names=[m["name"] for m in json.load(sys.stdin)["machines"]]; sys.exit(0 if sys.argv[1] in names and sys.argv[2] not in names else 1)' "$clone" "$old_name" || fail "vm ls after rename"
"$ctl" vm start "$clone"
expect survives "$portal" -m "$clone" -C "/home/$host_user" cat restart-token
pass "rename keeps the VM ID and the guest boots under the new name"

# --- delete ----------------------------------------------------------------
"$ctl" vm stop "$clone"
"$ctl" vm rm "$clone"
expect 3 status "$ctl" vm inspect "$clone"
"$ctl" vm rm "$machine"
expect 3 status "$ctl" vm inspect "$machine"
pass "vm rm removes both machines"
echo "PASS: CLI primitives complete"
