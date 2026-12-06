package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/legacy"
)

const (
	engineProvisionMarkerFile = "mach-engine-provisioned"
	engineDockerVersion       = "26.1.4"
	engineK3sVersion          = "v1.36.5+k3s1"
	engineDockerSHA256        = "6f1a5fb161aef875d305ee4f79e65492b3c13e90dbe0a339df2ad6515e4f6849"
)

type engineProvision struct {
	Schema        int
	MachineID     string
	DockerVersion string
	K3sVersion    string
	CreatedAt     time.Time
}

func writeEngineProvision(directory string, m engineProvision) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshal engine provision marker: %w", err)
	}
	temporary, err := os.CreateTemp(directory, ".mach-engine-provisioned-*")
	if err != nil {
		return fmt.Errorf("create engine provision marker: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("protect engine provision marker: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write engine provision marker: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close engine provision marker: %w", err)
	}
	if err := os.Rename(temporaryPath, filepath.Join(directory, engineProvisionMarkerFile)); err != nil {
		return fmt.Errorf("publish engine provision marker: %w", err)
	}
	return nil
}

func verifyEngineProvision(machine legacy.Machine) error {
	data, mode, err := readRegular(filepath.Join(machine.Directory, engineProvisionMarkerFile))
	if err != nil {
		return fmt.Errorf("read engine provision marker: %w", err)
	}
	if mode.Perm()&0o077 != 0 {
		return errors.New("engine provision marker must not be accessible to other users")
	}
	var marker engineProvision
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&marker); err != nil {
		return fmt.Errorf("parse engine provision marker: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("parse engine provision marker: trailing data")
	}
	if marker.Schema != 1 || marker.MachineID != machine.ID {
		return errors.New("engine provision marker does not match the selected machine")
	}
	managedID, managedMode, err := readRegular(filepath.Join(machine.Directory, managedDiskMarker))
	if err != nil || managedMode.Perm()&0o077 != 0 || string(managedID) != machine.ID {
		return errors.New("engine provision managed-disk identity does not match the selected machine")
	}
	return nil
}

func engineProvisionScript() string {
	return `#!/bin/sh
set -u

DOCKER_VERSION="26.1.4"
DOCKER_SHA256="6f1a5fb161aef875d305ee4f79e65492b3c13e90dbe0a339df2ad6515e4f6849"
K3S_VERSION="v1.36.5+k3s1"

docker_ready=false
if command -v dockerd >/dev/null 2>&1 && dockerd --version 2>/dev/null | grep -F "$DOCKER_VERSION" >/dev/null && [ -S /var/run/docker.sock ]; then
    docker_ready=true
fi
if [ "$docker_ready" != true ]; then
    tmpdir=$(mktemp -d) || exit 21
    trap 'rm -rf "$tmpdir"' EXIT HUP INT TERM
    if ! curl -fsSL --connect-timeout 8 --max-time 120 --retry 3 https://download.docker.com/linux/static/stable/aarch64/docker-26.1.4.tgz -o "$tmpdir/docker.tgz"; then
        exit 21
    fi
    if ! printf '%s  %s\n' "$DOCKER_SHA256" "$tmpdir/docker.tgz" | sha256sum -c - >/dev/null; then
        exit 20
    fi
    if ! tar -xzf "$tmpdir/docker.tgz" -C "$tmpdir"; then
        exit 21
    fi
    for binary in "$tmpdir"/docker/docker* "$tmpdir"/docker/containerd* "$tmpdir"/docker/ctr "$tmpdir"/docker/runc; do
        [ -f "$binary" ] && install -m 0755 "$binary" /usr/bin/ || exit 21
    done
    mkdir -p /etc/docker || exit 21
    cat > /etc/docker/daemon.json <<'EOF'
{
  "log-driver": "json-file",
  "log-opts": {"max-size": "10m", "max-file": "3"},
  "features": {"buildkit": true}
}
EOF
    cat > /etc/systemd/system/docker.service <<'EOF'
[Unit]
Description=Docker Application Container Engine
Documentation=https://docs.docker.com
After=network-online.target firewalld.service
Wants=network-online.target

[Service]
Type=notify
ExecStart=/usr/bin/dockerd
ExecReload=/bin/kill -s HUP $MAINPID
TimeoutStartSec=0
RestartSec=2
Restart=always
StartLimitBurst=3
StartLimitInterval=60s
LimitNOFILE=infinity
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
Delegate=yes
KillMode=process

[Install]
WantedBy=multi-user.target
EOF
    getent group docker >/dev/null 2>&1 || groupadd --system docker || exit 21
    systemctl daemon-reload && systemctl enable --now docker || exit 21
    i=0
    while [ "$i" -lt 30 ]; do
        [ -S /var/run/docker.sock ] && break
        i=$((i + 1))
        sleep 1
    done
    [ -S /var/run/docker.sock ] || exit 21
fi

mkdir -p /etc/rancher/k3s || exit 22
cat > /etc/rancher/k3s/config.yaml <<'EOF'
disable:
  - traefik
tls-san:
  - 127.0.0.1
  - k8s.mach.local
EOF
if ! command -v k3s >/dev/null 2>&1 || ! k3s --version 2>/dev/null | grep -F "$K3S_VERSION" >/dev/null; then
    installer=$(mktemp) || exit 22
    if ! curl -sfL https://get.k3s.io -o "$installer"; then
        rm -f "$installer"
        exit 22
    fi
    if ! INSTALL_K3S_VERSION="$K3S_VERSION" INSTALL_K3S_EXEC="server" sh -s - < "$installer"; then
        rm -f "$installer"
        exit 22
    fi
    rm -f "$installer"
fi
systemctl enable --now k3s || exit 22
i=0
while [ "$i" -lt 120 ]; do
    [ -f /etc/rancher/k3s/k3s.yaml ] && exit 0
    i=$((i + 1))
    sleep 1
done
exit 22
`
}
