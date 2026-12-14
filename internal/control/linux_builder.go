package control

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	defaultLinuxBuilderPort = 22422
	linuxBuilderUsers       = 32
	linuxBuilderNixVersion  = "2.36.1"
	linuxBuilderNixSHA256   = "ca50328973f037ebb2be99c06929b460c225360d400a41c7d31ea005138333ec"
	linuxBuilderNixArchive  = "nix-" + linuxBuilderNixVersion + "-aarch64-linux"
	linuxBuilderNixURL      = "https://releases.nixos.org/nix/nix-" + linuxBuilderNixVersion + "/" + linuxBuilderNixArchive + ".tar.xz"
	linuxBuilderNixProfile  = "/nix/var/nix/profiles/mach-linux-builder"
	linuxBuilderNixBin      = linuxBuilderNixProfile + "/bin"
)

type linuxBuilderRelay struct {
	managedTCPRelay
	machineID string
}

func (s *server) builderDir() string { return filepath.Join(s.root, "linux-builder") }

func (s *server) builderEnabled() bool {
	if os.Getenv("MACH_LINUX_BUILDER") == "1" {
		return true
	}
	b, err := os.ReadFile(filepath.Join(s.builderDir(), "enabled"))
	return err == nil && string(b) == "enabled\n"
}
func (s *server) getLinuxBuilder() *api.GetEngineResponse {
	s.engineMu.RLock()
	defer s.engineMu.RUnlock()
	state := "disabled"
	diagnostic := s.builderError
	if s.builderEnabled() {
		state = "unavailable"
		if s.builderRelay != nil {
			if s.linuxBuilderRunning() {
				state = "running"
			} else {
				diagnostic = "mach-system is unavailable; run machctl builder enable to retry"
			}
		}
	}
	return &api.GetEngineResponse{Engine: &api.Engine{Name: "linux-builder", State: state, Diagnostic: diagnostic}}
}
func (s *server) setLinuxBuilder(ctx context.Context, desired string) (*api.SetEngineStateResponse, error) {
	if desired != "enabled" && desired != "disabled" && desired != "gc" {
		return nil, status.Error(codes.InvalidArgument, "builder state must be enabled, disabled, or gc")
	}
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if desired == "disabled" && os.Getenv("MACH_LINUX_BUILDER") == "1" {
		return nil, status.Error(codes.FailedPrecondition, "MACH_LINUX_BUILDER=1 overrides runtime disable")
	}
	if desired == "enabled" && s.linuxBuilderRunning() {
		return builderOperation("running"), nil
	}
	if desired == "disabled" {
		s.stopLinuxBuilderRelay()
		if info, err := os.Lstat(s.builderDir()); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return nil, status.Error(codes.FailedPrecondition, "linux-builder directory must not be a symlink")
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		if err := os.Remove(filepath.Join(s.builderDir(), "enabled")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, status.Error(codes.Internal, err.Error())
		}
		s.builderError = ""
		state, err := s.load()
		if err == nil {
			machine, selectErr := selectLegacyDockerMachine(s.root, state.Machines)
			if selectErr == nil && machine.Config.Name == "mach-system" && machine.IsSystem() && s.workers.state(machine.ID) != "unknown" {
				client, cleanup, guestErr := s.runningMachineGuestClient(ctx, machine.ID)
				if guestErr != nil {
					return nil, guestErr
				}
				defer cleanup()
				if err := runLinuxBuilderGuest(ctx, client, linuxBuilderDisableScript, nil); err != nil {
					return nil, err
				}
			}
		}
		return builderOperation("disabled"), nil
	}
	if desired == "enabled" && os.Getenv("MACH_LINUX_BUILDER") != "1" {
		if err := s.prepareBuilderDir(); err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		if err := atomicWrite(filepath.Join(s.builderDir(), "enabled"), []byte("enabled\n"), 0600); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	err := s.startLinuxBuilder(ctx, desired == "gc")
	if err != nil {
		s.builderError = err.Error()
		return nil, err
	}
	s.builderError = ""
	if desired == "gc" {
		return builderOperation("gc"), nil
	}
	return builderOperation("running"), nil
}

// linuxBuilderRunning is called with engineMu held.
func (s *server) linuxBuilderRunning() bool {
	if s.builderRelay == nil || s.workers.state(s.builderRelay.machineID) != "running" {
		return false
	}
	select {
	case <-s.builderRelay.done:
		return false
	default:
		return true
	}
}

func builderOperation(state string) *api.SetEngineStateResponse {
	return &api.SetEngineStateResponse{Operation: &api.Operation{Resource: "linux-builder", State: state}}
}
func (s *server) restoreLinuxBuilder(ctx context.Context) {
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	if ctx.Err() != nil || !s.builderEnabled() || s.linuxBuilderRunning() {
		return
	}
	if err := s.startLinuxBuilder(ctx, false); err != nil {
		s.builderError = err.Error()
		logx.From(ctx).Warn("Linux builder restore failed", "error", err)
	}
}
func (s *server) prepareBuilderDir() error {
	dir := s.builderDir()
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, " \t\r\n\v\f#;") {
		return errors.New("Linux builder requires an absolute state directory without whitespace, #, or ;")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return errors.New("linux-builder directory must be private and not a symlink")
	}
	return nil
}
func (s *server) builderKeys(ctx context.Context) ([]byte, []byte, []byte, error) {
	if err := s.prepareBuilderDir(); err != nil {
		return nil, nil, nil, err
	}
	var public [2][]byte
	for index, name := range []string{"client", "host"} {
		path := filepath.Join(s.builderDir(), name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			if _, pubErr := os.Lstat(path + ".pub"); !errors.Is(pubErr, os.ErrNotExist) {
				return nil, nil, nil, fmt.Errorf("incomplete builder key %s", name)
			}
			out, genErr := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path).CombinedOutput()
			if genErr != nil {
				return nil, nil, nil, fmt.Errorf("generate builder key: %s: %w", strings.TrimSpace(string(out)), genErr)
			}
			info, err = os.Lstat(path)
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, nil, nil, fmt.Errorf("builder private key %s must be a private regular file", name)
		}
		pubInfo, err := os.Lstat(path + ".pub")
		if err != nil || !pubInfo.Mode().IsRegular() {
			return nil, nil, nil, fmt.Errorf("builder public key %s must be a regular file", name)
		}
		pub, err := os.ReadFile(path + ".pub")
		if err != nil {
			return nil, nil, nil, err
		}
		derived, err := exec.CommandContext(ctx, "ssh-keygen", "-y", "-P", "", "-f", path).Output()
		if err != nil {
			return nil, nil, nil, fmt.Errorf("invalid builder key %s: %w", name, err)
		}
		fields, expected := strings.Fields(string(pub)), strings.Fields(string(derived))
		if len(fields) < 2 || len(expected) < 2 || fields[0] != "ssh-ed25519" || fields[0] != expected[0] || fields[1] != expected[1] {
			return nil, nil, nil, fmt.Errorf("builder key %s does not match public key", name)
		}
		public[index] = []byte(strings.Join(expected[:2], " ") + "\n")
	}
	host, err := os.ReadFile(filepath.Join(s.builderDir(), "host"))
	if err != nil {
		return nil, nil, nil, err
	}
	return public[0], host, public[1], nil
}
func (s *server) startLinuxBuilder(ctx context.Context, gc bool) error {
	if gc && !s.builderEnabled() {
		return status.Error(codes.FailedPrecondition, "Linux builder is disabled")
	}
	state, err := s.load()
	if err != nil {
		return err
	}
	machine, err := selectLegacyDockerMachine(s.root, state.Machines)
	if errors.Is(err, os.ErrNotExist) || (err == nil && (machine.Config.Name != "mach-system" || !machine.IsSystem())) {
		return status.Error(codes.FailedPrecondition, "verified mach-system is required; run machctl docker enable first")
	}
	if err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	if err := validateLegacyDockerDisk(machine); err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	script := linuxBuilderGCScript
	var input []byte
	var record string
	var listener net.Listener
	if !gc {
		s.stopLinuxBuilderRelay()
		port := defaultLinuxBuilderPort
		if value := os.Getenv("MACH_LINUX_BUILDER_PORT"); value != "" {
			port, err = strconv.Atoi(value)
			if err != nil || port < 1 || port > 65535 {
				return status.Error(codes.InvalidArgument, "invalid MACH_LINUX_BUILDER_PORT")
			}
		}
		clientKey, hostKey, hostPub, err := s.builderKeys(ctx)
		if err != nil {
			return status.Error(codes.FailedPrecondition, err.Error())
		}
		record, err = linuxBuilderRecord(s.builderDir(), port, hostPub, machine.Config.CPUs)
		if err != nil {
			return status.Error(codes.FailedPrecondition, err.Error())
		}
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return status.Errorf(codes.Unavailable, "bind Linux builder: %v", err)
		}
		defer func() {
			if listener != nil {
				_ = listener.Close()
			}
		}()
		script = linuxBuilderSetupScript
		input = fmt.Appendf(nil, "%s\n%s\n%d\n", base64.StdEncoding.EncodeToString(clientKey), base64.StdEncoding.EncodeToString(hostKey), linuxBuilderUsers)
	}
	client, cleanup, err := (controllerDockerBackend{server: s}).startGuest(ctx, s.snapshot(state.Config, machine))
	if err != nil {
		return err
	}
	defer cleanup()
	installCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if err := runLinuxBuilderGuest(installCtx, client, script, input); err != nil {
		return err
	}
	if gc {
		return nil
	}
	conn, err := Connect(s.root)
	if err != nil {
		return status.Errorf(codes.Unavailable, "connect builder relay: %v", err)
	}
	relayCtx, relayCancel := context.WithCancel(context.Background())
	relay := &linuxBuilderRelay{
		managedTCPRelay: managedTCPRelay{listener: listener, conn: conn, cancel: relayCancel, done: make(chan error, 1)},
		machineID:       machine.ID,
	}
	s.builderRelay = relay
	listener = nil
	go func() {
		err := serveGuestTCPConnections(relayCtx, relay.listener, api.NewMachineServiceClient(conn), machine.ID, "127.0.0.1:22422")
		relay.done <- err
		close(relay.done)
		if relayCtx.Err() == nil {
			s.engineMu.Lock()
			if s.builderRelay == relay {
				s.builderRelay = nil
				_ = conn.Close()
				s.removeBuilderMachines()
				s.builderError = fmt.Sprintf("builder relay stopped: %v", err)
			}
			s.engineMu.Unlock()
		}
	}()
	path := filepath.Join(s.builderDir(), "machines")
	if err := atomicWrite(path, []byte(record), 0600); err != nil {
		s.stopLinuxBuilderRelay()
		return status.Error(codes.Internal, err.Error())
	}
	return nil
}
func linuxBuilderRecord(dir string, port int, hostPub []byte, cpus uint32) (string, error) {
	key := filepath.Join(dir, "client")
	if !filepath.IsAbs(key) || strings.ContainsAny(key, " \t\r\n\v\f#;") {
		return "", errors.New("builder key path contains unsupported characters")
	}
	// Mach does not enable nested virtualization for mach-system.
	jobs := min(linuxBuilderUsers, max(1, cpus))
	return fmt.Sprintf("ssh-ng://mach-nix@127.0.0.1:%d aarch64-linux %s %d 1 big-parallel - %s\n", port, key, jobs, base64.StdEncoding.EncodeToString(hostPub)), nil
}
func (s *server) removeBuilderMachines() {
	info, err := os.Lstat(s.builderDir())
	if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		_ = os.Remove(filepath.Join(s.builderDir(), "machines"))
	}
}
func (s *server) stopLinuxBuilderRelay() {
	s.removeBuilderMachines()
	relay := s.builderRelay
	if relay == nil {
		return
	}
	s.builderRelay = nil
	relay.cancel()
	_ = relay.listener.Close()
	<-relay.done
	_ = relay.conn.Close()
}
func runLinuxBuilderGuest(ctx context.Context, client guest.GuestServiceClient, script string, input []byte) error {
	stream, err := openGuestExec(ctx, client, &guest.ExecStart{User: "root", Arguments: []string{"/bin/sh", "-c", script}})
	if err != nil {
		return err
	}
	if len(input) > 0 {
		if err := stream.Send(&guest.ExecRequest{Payload: &guest.ExecRequest_Stdin{Stdin: input}}); err != nil {
			return err
		}
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	var diagnostic []byte
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return status.Error(codes.Unavailable, "builder guest command ended without exit status")
		}
		if err != nil {
			return err
		}
		switch p := msg.GetPayload().(type) {
		case *guest.ExecResponse_Stderr:
			diagnostic = appendEngineProvisionStderr(diagnostic, p.Stderr)
		case *guest.ExecResponse_Error:
			return status.Error(codes.FailedPrecondition, p.Error)
		case *guest.ExecResponse_ExitCode:
			if p.ExitCode != 0 {
				return status.Errorf(codes.FailedPrecondition, "builder guest setup failed (%d): %s", p.ExitCode, strings.TrimSpace(string(diagnostic)))
			}
			return nil
		}
	}
}

const linuxBuilderDisableScript = `set -eu
if [ -f /etc/systemd/system/mach-linux-builder-sshd.service ]; then
  systemctl stop mach-linux-builder-sshd.service nix-daemon.service
fi
`

const linuxBuilderGCScript = `set -eu
if [ ! -f /var/lib/mach-linux-builder/owned ] || [ ! -x ` + linuxBuilderNixBin + `/nix-store ]; then
  echo 'builder is not provisioned' >&2
  exit 1
fi
systemctl start nix-daemon.service
export NIX_REMOTE=daemon
exec ` + linuxBuilderNixBin + `/nix-store --gc
`

const linuxBuilderSetupScript = `set -eu
export DEBIAN_FRONTEND=noninteractive
[ "$(uname -m)" = aarch64 ] || { echo 'builder requires aarch64 Linux' >&2; exit 1; }
[ -f /etc/debian_version ] || { echo 'builder requires Debian' >&2; exit 1; }
IFS= read -r client_key
IFS= read -r host_key
IFS= read -r build_users
package_installed() {
  [ "$(dpkg-query -W -f='${Status}' "$1" 2>/dev/null || true)" = 'install ok installed' ]
}
if [ ! -f /var/lib/mach-linux-builder/owned ]; then
  if [ -e /nix ] || [ -L /nix ] || [ -e /etc/nix ] || [ -L /etc/nix ] ||
     command -v nix >/dev/null || command -v nix-daemon >/dev/null ||
     getent passwd mach-nix >/dev/null || getent group nixbld >/dev/null || package_installed nix-bin; then
    echo 'existing Nix installation conflicts with Mach builder' >&2; exit 1
  fi
  mkdir -p /var/lib/mach-linux-builder
  chmod 700 /var/lib/mach-linux-builder
  touch /var/lib/mach-linux-builder/owned
fi
set --
for package in ca-certificates curl openssh-server xz-utils; do
  package_installed "$package" || set -- "$@" "$package"
done
if [ "$#" -gt 0 ]; then
  apt-get update -qq
  apt-get install -y "$@"
fi

getent group nixbld >/dev/null || groupadd --system nixbld
for i in $(seq 1 "$build_users"); do
  if ! getent passwd "nixbld$i" >/dev/null; then
    useradd --system --no-create-home --home-dir /var/empty --shell /usr/sbin/nologin \
      --gid nixbld --groups nixbld "nixbld$i"
  fi
done
getent passwd mach-nix >/dev/null || useradd --system --create-home --shell /bin/sh mach-nix

if [ "$(` + linuxBuilderNixBin + `/nix-daemon --version 2>/dev/null || true)" != 'nix-daemon (Nix) ` + linuxBuilderNixVersion + `' ]; then
  tmp=$(mktemp -d /var/tmp/mach-linux-builder.XXXXXX)
  trap 'rm -rf -- "$tmp"' EXIT
  curl --fail --silent --show-error --location --retry 3 '` + linuxBuilderNixURL + `' -o "$tmp/nix.tar.xz"
  printf '%s  %s\n' '` + linuxBuilderNixSHA256 + `' "$tmp/nix.tar.xz" | sha256sum --check
  tar -xJf "$tmp/nix.tar.xz" -C "$tmp"
  unpacked="$tmp/` + linuxBuilderNixArchive + `"
  set -- "$unpacked"/store/*-nix-` + linuxBuilderNixVersion + `
  if [ "$#" -ne 1 ] || [ ! -x "$1/bin/nix-daemon" ]; then
    echo 'Nix release archive is missing the expected daemon' >&2; exit 1
  fi
  nix_path="/nix/store/${1##*/}"
  chmod -R a-w "$unpacked/store"

  if [ -f /etc/systemd/system/mach-linux-builder-sshd.service ]; then
    systemctl stop mach-linux-builder-sshd.service
  fi
  systemctl disable --now nix-daemon.socket 2>/dev/null || true
  if systemctl is-active --quiet nix-daemon.service; then
    systemctl stop nix-daemon.service
  fi
  if dpkg-query -W nix-setup-systemd >/dev/null 2>&1 || dpkg-query -W nix-bin >/dev/null 2>&1; then
    apt-get purge -y nix-setup-systemd nix-bin
  fi

  install -d -m 1775 -g nixbld /nix/store
  install -d -m 0755 /nix/var/nix/profiles
  for path in "$unpacked"/store/*; do
    # Replace collisions from the verified closure, including partial copies from a failed setup.
    rm -rf -- "/nix/store/${path##*/}"
    cp -RP --preserve=mode,timestamps "$path" /nix/store/
  done
  NIX_REMOTE=local "$nix_path/bin/nix-store" --load-db < "$unpacked/.reginfo"
  # Profiles are GC roots. Keep the Nix closure live across builder gc and upgrades.
  ln -sfnT "$nix_path" ` + linuxBuilderNixProfile + `
fi

mkdir -p /etc/nix /run/sshd
cat > /etc/nix/nix.conf <<'NIXCONF'
sandbox = true
sandbox-fallback = false
build-users-group = nixbld
trusted-users = root mach-nix
ssl-cert-file = /etc/ssl/certs/ca-certificates.crt
NIXCONF
rm -f /etc/systemd/system/nix-daemon.service.d/mach-builder.conf
cat > /etc/systemd/system/nix-daemon.service <<'UNIT'
[Unit]
Description=Mach Linux builder Nix daemon
RequiresMountsFor=/nix
[Service]
Environment=NIX_REMOTE=local
ExecStart=` + linuxBuilderNixBin + `/nix-daemon
InaccessiblePaths=-/Users
Restart=on-failure
UNIT
printf '%s' "$client_key" | base64 -d > /etc/ssh/mach-builder-authorized_keys
printf '%s' "$host_key" | base64 -d > /var/lib/mach-linux-builder/host_key
chmod 644 /etc/ssh/mach-builder-authorized_keys
chmod 600 /var/lib/mach-linux-builder/host_key
cat > /var/lib/mach-linux-builder/serve <<'SERVE'
#!/bin/sh
[ "$SSH_ORIGINAL_COMMAND" = 'nix-daemon --stdio' ] || exit 1
export NIX_REMOTE=daemon
exec ` + linuxBuilderNixBin + `/nix-daemon --stdio
SERVE
chmod 755 /var/lib/mach-linux-builder /var/lib/mach-linux-builder/serve
cat > /var/lib/mach-linux-builder/sshd_config <<'SSHCONF'
Port 22422
ListenAddress 127.0.0.1
HostKey /var/lib/mach-linux-builder/host_key
PidFile /run/mach-linux-builder-sshd.pid
AuthorizedKeysFile /etc/ssh/mach-builder-authorized_keys
PermitRootLogin no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
PermitEmptyPasswords no
AllowUsers mach-nix
DisableForwarding yes
PermitTunnel no
PermitTTY no
PermitUserRC no
ForceCommand /var/lib/mach-linux-builder/serve
UsePAM yes
SSHCONF
cat > /etc/systemd/system/mach-linux-builder-sshd.service <<'UNIT'
[Unit]
Description=Mach Linux builder SSH endpoint
After=nix-daemon.service
Requires=nix-daemon.service
[Service]
ExecStart=/usr/sbin/sshd -D -e -f /var/lib/mach-linux-builder/sshd_config
InaccessiblePaths=-/Users
Restart=on-failure
UNIT
/usr/sbin/sshd -t -f /var/lib/mach-linux-builder/sshd_config
systemctl daemon-reload
systemctl restart nix-daemon.service
systemctl restart mach-linux-builder-sshd.service
systemctl is-active --quiet nix-daemon.service
systemctl is-active --quiet mach-linux-builder-sshd.service
`
