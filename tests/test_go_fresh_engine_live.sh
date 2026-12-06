#!/usr/bin/env bash
# Fresh Docker and K3s provisioning smoke test. Do not run against real Mach state.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Fresh engine live tests require Apple Silicon macOS 26 or newer" >&2
    exit 5
fi
version=$(sw_vers -productVersion)
if (( ${version%%.*} < 26 || EUID == 0 )); then
    echo "Run fresh engine live tests as a standard user on macOS 26 or newer" >&2
    exit 5
fi
for command in codesign curl docker go python3; do
    command -v "$command" >/dev/null || { echo "$command is required" >&2; exit 5; }
done

cd "$(dirname "$0")/.."
scratch=$(mktemp -d /private/tmp/mg/fe.XXXX)
controller_pid=
web_started=0
enable_started=0
docker_ready_started=0
k3s_ready_started=0

cleanup() {
    local result=$?
    trap - EXIT
    set +e
    if (( web_started )); then
        DOCKER_HOST="unix://$MACH_HOME/run/docker.sock" docker rm -f fe-web >/dev/null 2>&1 || true
    fi
    if [[ -n $controller_pid ]]; then
        "$ctl" docker stop >/dev/null 2>&1 || true
        if (( result != 0 )); then
            "$ctl" system logs --json >"$scratch/controller-events.jsonl" 2>&1 || true
        fi
        kill -TERM "$controller_pid" 2>/dev/null || true
        wait "$controller_pid" || true
    fi
    if (( result == 0 )); then
        find "$scratch" -xdev -depth -delete
    else
        echo "Test state and logs retained at $scratch" >&2
        [[ ! -f $scratch/controller.log ]] || tail -n 30 "$scratch/controller.log" >&2 || true
    fi
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

unset MACH_VMNET_SUBNET MACH_VMNET_GUEST_IP MACH_VMNET_TCP_PORT MACH_VMNET_UDP_PORT
export MACH_HOME="$scratch/state"
export DOCKER_CONFIG="$scratch/docker-config"
export KUBECONFIG="$scratch/kubeconfig"
export MACH_DNS_ADDRESS="${MACH_DNS_ADDRESS:-127.0.0.1:38176}"
export MACH_PROXY_ADDRESS="${MACH_PROXY_ADDRESS:-127.0.0.1:38177}"
mkdir -m 700 "$MACH_HOME" "$DOCKER_CONFIG"
touch "$KUBECONFIG"
chmod 600 "$KUBECONFIG"

CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$scratch/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$scratch/mach-agent" ./cmd/mach-agent
codesign --force --entitlements "${MACH_GO_ENTITLEMENTS:-entitlements.plist}" --sign "${MACH_GO_SIGNING_IDENTITY:--}" "$scratch/machd"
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
        if [[ -S $MACH_HOME/run/machd.sock ]] && "$ctl" system status >/dev/null 2>&1; then
            return
        fi
        kill -0 "$controller_pid"
        sleep 0.1
    done
    echo "Timed out waiting for the production-mode controller" >&2
    return 1
}

engine_state() {
    "$ctl" "$1" status --json | python3 -c '
import json, sys
data = json.load(sys.stdin)
print(data.get("engine", data).get("state", ""))
'
}

wait_for_state() { # seconds engine wanted-state
    local deadline=$((SECONDS + $1)) engine=$2 wanted=$3 state
    while :; do
        state=$(engine_state "$engine" 2>/dev/null || true)
        [[ $state == "$wanted" ]] && return
        (( SECONDS < deadline )) || { echo "$engine did not reach $wanted (last state: ${state:-unavailable})" >&2; return 1; }
        sleep 2
    done
}

start_controller
"$ctl" config set rosetta false >/dev/null

before=$(engine_state docker)
[[ $before != running ]] || { echo "fresh Docker unexpectedly running" >&2; exit 1; }

echo "Enabling fresh Docker and K3s (may take up to 15 minutes)"
enable_started=$SECONDS
time "$ctl" docker enable
echo "docker enable elapsed: $((SECONDS - enable_started))s"

docker_ready_started=$SECONDS
wait_for_state 600 docker running
echo "docker ready elapsed: $((SECONDS - docker_ready_started))s"

docker_socket="unix://$MACH_HOME/run/docker.sock"
server_version=$(DOCKER_HOST="$docker_socket" docker version --format '{{.Server.Version}}')
[[ $server_version == 26.1.4 ]] || { echo "Docker server version is $server_version, want 26.1.4" >&2; exit 1; }
[[ $(DOCKER_HOST="$docker_socket" docker run --rm alpine:3 echo fresh-ok) == fresh-ok ]]

DOCKER_HOST="$docker_socket" docker run -d -p 127.0.0.1:38178:80 --name fe-web nginx:alpine >/dev/null
web_started=1
deadline=$((SECONDS + 30))
until curl -fsS --max-time 2 http://127.0.0.1:38178/ >/dev/null; do
    (( SECONDS < deadline )) || { echo "published nginx port did not become reachable" >&2; exit 1; }
    sleep 1
done
DOCKER_HOST="$docker_socket" docker rm -f fe-web >/dev/null
web_started=0

k3s_ready_started=$SECONDS
wait_for_state 300 k8s reachable
echo "k3s ready elapsed: $((SECONDS - k3s_ready_started))s"

if command -v kubectl >/dev/null; then
    # docker enable must have written the mach context into $KUBECONFIG itself.
    kubectl config get-contexts mach >/dev/null || { echo "docker enable did not write kube context mach" >&2; exit 1; }
    [[ $(kubectl config view -o jsonpath='{.clusters[?(@.name=="mach")].cluster.server}') == https://127.0.0.1:26443 ]] ||
        { echo "kube context mach does not point at the K3s relay" >&2; exit 1; }
    "$ctl" k8s kubeconfig >"$scratch/standalone.kubeconfig"
    deadline=$((SECONDS + 180))
    until kubectl --context mach get nodes --no-headers 2>/dev/null | awk '$2 == "Ready" { found=1 } END { exit !found }'; do
        (( SECONDS < deadline )) || { echo "K3s node did not become Ready" >&2; exit 1; }
        sleep 2
    done
    kubectl --kubeconfig "$scratch/standalone.kubeconfig" --context mach get nodes --no-headers | grep -q ' Ready ' ||
        { echo "machctl k8s kubeconfig output is not usable" >&2; exit 1; }
    echo "kube context mach: written by docker enable, node Ready"
else
    echo "kubectl is not installed; skipping K3s node readiness check"
fi

if "$portal" -u root -m mach-system k3s crictl images | awk 'NR > 1 && $1 ~ /(^|\/)alpine$/ && $2 == "3" { found=1 } END { exit found ? 0 : 1 }'; then
    echo "Docker alpine:3 appeared in the K3s containerd image store" >&2
    exit 1
fi

"$ctl" docker stop
"$ctl" docker start
DOCKER_HOST="$docker_socket" docker ps >/dev/null
echo "fresh engine live: PASS"
