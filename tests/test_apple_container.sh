#!/usr/bin/env bash
set -euo pipefail

CONTAINER_BIN=${CONTAINER_BIN:-/usr/local/bin/container}
EXPECTED_VERSION=1.7.1
TEST_ID="mach-apple-$(date +%Y%m%d%H%M%S)-$$"
VOLUME="$TEST_ID-volume"
PORT_CONTAINER="$TEST_ID-port"
BUILD_TAG="$TEST_ID-build:latest"
CLUSTER="$TEST_ID-cluster"
TEST_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/mach-apple-test.XXXXXX")
KUBECONFIG="$TEST_ROOT/kubeconfig"
export KUBECONFIG
BUILDKIT_EXISTED=0
if "$CONTAINER_BIN" inspect buildkit >/dev/null 2>&1; then
    BUILDKIT_EXISTED=1
fi

cleanup() {
    "$CONTAINER_BIN" stop "$PORT_CONTAINER" >/dev/null 2>&1 || true
    "$CONTAINER_BIN" rm "$PORT_CONTAINER" >/dev/null 2>&1 || true
    "$CONTAINER_BIN" volume rm "$VOLUME" >/dev/null 2>&1 || true
    "$CONTAINER_BIN" image rm "$BUILD_TAG" >/dev/null 2>&1 || true
    if [[ "$BUILDKIT_EXISTED" == 0 ]]; then
        "$CONTAINER_BIN" stop buildkit >/dev/null 2>&1 || true
        "$CONTAINER_BIN" rm buildkit >/dev/null 2>&1 || true
    fi
    if [[ "${MACH_TEST_APPLE_CLUSTER:-0}" == 1 ]]; then
        "$CONTAINER_BIN" cluster delete --name "$CLUSTER" >/dev/null 2>&1 || true
    fi
    case "$TEST_ROOT" in
        "${TMPDIR:-/tmp}"/mach-apple-test.*) rm -rf "$TEST_ROOT" ;;
        *) echo "Refusing to remove unexpected test root: $TEST_ROOT" >&2 ;;
    esac
}
trap cleanup EXIT INT TERM

[[ -x "$CONTAINER_BIN" ]] || { echo "Apple container CLI not found: $CONTAINER_BIN" >&2; exit 1; }
VERSION_JSON=$($CONTAINER_BIN system version --format json)
[[ "$VERSION_JSON" == *'"appName":"container"'* && "$VERSION_JSON" == *'"version":"'"$EXPECTED_VERSION"'"'* ]] || {
    echo "Apple container $EXPECTED_VERSION is required: $VERSION_JSON" >&2
    exit 1
}
STATUS_JSON=$($CONTAINER_BIN system status --format json)
[[ "$STATUS_JSON" == *'"status":"running"'* ]] || {
    echo "Apple container must already be running; refusing to change its prior state" >&2
    exit 1
}

echo "[run]"
# The command substitution must execute inside the Linux guest.
# shellcheck disable=SC2016
$CONTAINER_BIN run --rm --name "$TEST_ID-run" docker.io/library/alpine:3.20 \
    /bin/sh -c 'test "$(uname -m)" = aarch64 && echo MACH_RUN_OK'

echo "[volume]"
$CONTAINER_BIN volume create "$VOLUME" >/dev/null
$CONTAINER_BIN run --rm --name "$TEST_ID-volume-write" -v "$VOLUME:/data" \
    docker.io/library/alpine:3.20 /bin/sh -c 'echo MACH_VOLUME_OK >/data/proof'
[[ $($CONTAINER_BIN run --rm --name "$TEST_ID-volume-read" -v "$VOLUME:/data" \
    docker.io/library/alpine:3.20 cat /data/proof) == *MACH_VOLUME_OK* ]]

echo "[published port]"
HOST_PORT=$(/usr/bin/python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
$CONTAINER_BIN run -d --name "$PORT_CONTAINER" -p "127.0.0.1:$HOST_PORT:8080" \
    docker.io/library/python:3.13-alpine /bin/sh -c \
    'mkdir -p /www; echo MACH_PORT_OK >/www/index.html; cd /www; exec python3 -m http.server 8080' >/dev/null
PORT_OUTPUT=""
for _ in $(seq 1 45); do
    PORT_OUTPUT=$(/usr/bin/curl -fsS "http://127.0.0.1:$HOST_PORT/" 2>/dev/null || true)
    [[ "$PORT_OUTPUT" == MACH_PORT_OK ]] && break
    sleep 1
done
[[ "$PORT_OUTPUT" == MACH_PORT_OK ]]

echo "[build]"
$CONTAINER_BIN build --progress plain -t "$BUILD_TAG" tests/fixtures/apple-container-build
[[ $($CONTAINER_BIN run --rm --name "$TEST_ID-built" "$BUILD_TAG") == *mach-apple-build-ok* ]]

echo "[Rosetta]"
# The command substitution must execute inside the Linux guest.
# shellcheck disable=SC2016
[[ $($CONTAINER_BIN run --rm --name "$TEST_ID-rosetta" --platform linux/amd64 --rosetta \
    docker.io/library/alpine:3.20 /bin/sh -c 'test "$(uname -m)" = x86_64 && echo MACH_ROSETTA_OK') == *MACH_ROSETTA_OK* ]]

if [[ "${MACH_TEST_APPLE_CLUSTER:-0}" == 1 ]]; then
    echo "[cluster]"
    $CONTAINER_BIN cluster create --name "$CLUSTER" --shared-image-store
    $CONTAINER_BIN cluster write-config --name "$CLUSTER" --kubeconfig "$KUBECONFIG"
    /run/current-system/sw/bin/kubectl --kubeconfig "$KUBECONFIG" wait --for=condition=Ready nodes --all --timeout=180s
else
    echo "[cluster] skipped (set MACH_TEST_APPLE_CLUSTER=1)"
fi

echo "Apple container acceptance passed"
