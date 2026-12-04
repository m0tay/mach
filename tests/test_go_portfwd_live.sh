#!/usr/bin/env bash
# Assertion-only live check of Go published-port forwarding and the mach.local proxy.
# The coordinator starts the private controller and Docker engine first.
set -euo pipefail

usage() {
    echo "usage: MACHCTL=… MACH_HOME=… DOCKER_CONFIG=… MACH_PROXY_ADDRESS=host:port PF_PORT_A=… PF_PORT_B=… PF_IMAGE=… PF_SERVE=… [PF_TAG=…] $0" >&2
    exit 2
}
for v in MACHCTL MACH_HOME DOCKER_CONFIG MACH_PROXY_ADDRESS PF_PORT_A PF_PORT_B PF_IMAGE PF_SERVE; do
    [[ -n ${!v:-} ]] || usage
done
if [[ $(cd "$MACH_HOME" 2>/dev/null && pwd -P) == "$(cd "$HOME/.mach" 2>/dev/null && pwd -P || echo /nonexistent)" ]]; then
    echo "refusing to use $HOME/.mach as MACH_HOME" >&2
    exit 2
fi
export MACH_HOME DOCKER_CONFIG MACH_PROXY_ADDRESS
tag=${PF_TAG:-portfwd-$$-$(date +%s)}
d() { docker --context mach "$@"; }

remove_tagged() {
    local ids
    ids=$(d ps -aq --filter "label=io.machvm.test=$tag" 2>/dev/null) || return 0
    # shellcheck disable=SC2086
    [[ -z $ids ]] || d rm -f $ids >/dev/null 2>&1 || true
}
cleanup() {
    local status=$?
    trap - EXIT
    set +e
    remove_tagged
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

pass() { echo "PASS: $*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

# wait_for SECONDS DESCRIPTION COMMAND...
wait_for() {
    local deadline=$((SECONDS + $1)) what=$2
    shift 2
    until "$@" >/dev/null 2>&1; do
        (( SECONDS < deadline )) || fail "$what"
        sleep 0.5
    done
}
serves() { [[ $(curl -fsS --max-time 2 "http://127.0.0.1:$1/") == "$2" ]]; }
via_proxy() { [[ $(curl -fsS --max-time 3 -H "Host: $1" "http://$MACH_PROXY_ADDRESS/") == "$2" ]]; }
code_for() { curl -s -o /dev/null -w '%{http_code}' --max-time 3 -H "Host: $1" "http://$MACH_PROXY_ADDRESS/" || true; }
start() { # name port token
    d run -d --pull=never --name "$tag-$1" --label "io.machvm.test=$tag" -p "$2:80" "$PF_IMAGE" \
        sh -c "mkdir -p /www && printf %s '$3' > /www/index.html && $PF_SERVE" >/dev/null \
        || fail "start container $1"
}

token_a="token-a-$tag-$RANDOM"
token_b="token-b-$tag-$RANDOM"

"$MACHCTL" docker status --json >/dev/null || fail "machctl docker status --json"
pass "docker status"

start a "$PF_PORT_A" "$token_a"
wait_for 15 "host port $PF_PORT_A did not serve token A" serves "$PF_PORT_A" "$token_a"
pass "container A served on 127.0.0.1:$PF_PORT_A"

via_proxy "$tag-a.mach.local" "$token_a" || fail "proxy Host $tag-a.mach.local"
via_proxy "$tag-a.mach.local:80" "$token_a" || fail "proxy Host $tag-a.mach.local:80"
pass "proxy routes container A by name (with and without port)"

start b "$PF_PORT_B" "$token_b"
wait_for 15 "host port $PF_PORT_B did not serve token B" serves "$PF_PORT_B" "$token_b"
wait_for 15 "proxy did not route B" via_proxy "$tag-b.mach.local" "$token_b"
via_proxy "$tag-a.mach.local" "$token_a" || fail "proxy A after B started"
pass "container B served directly and through the proxy; A still routed"

for host in evil.com localhost "nope-$tag.mach.local"; do
    code=$(code_for "$host")
    [[ $code == 404 ]] || fail "proxy Host $host returned $code, want 404"
done
pass "non-mach.local and unknown hosts return 404"

d rm -f "$tag-b" >/dev/null || fail "remove container B"
wait_for 10 "port $PF_PORT_B still accepts connections" bash -c "! nc -z -G 1 127.0.0.1 $PF_PORT_B"
serves "$PF_PORT_A" "$token_a" || fail "port A stopped serving after B removed"
pass "port B released; port A unaffected"

d exec "$tag-a" sh -c 'head -c 5242880 /dev/urandom > /www/big.bin' || fail "create large file"
want=$(d exec "$tag-a" sha256sum /www/big.bin | awk '{print $1}')
got=$(curl -fsS --max-time 30 "http://127.0.0.1:$PF_PORT_A/big.bin" | shasum -a 256 | awk '{print $1}')
[[ -n $want && $want == "$got" ]] || fail "5 MiB body checksum mismatch (guest $want, host $got)"
pass "5 MiB body intact through port A"

events=$("$MACHCTL" system logs --json) || fail "machctl system logs --json"
matches=$(grep 'portforward\.bound' <<<"$events" | grep "\"$PF_PORT_A\"" || true)
[[ -n $matches ]] || fail "no portforward.bound event for port $PF_PORT_A"
echo "$matches"
pass "portforward.bound event for $PF_PORT_A"

remove_tagged
echo "portfwd live: PASS"
