package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/logx"
	"github.com/m0tay/mach/internal/networkhelper"

	"go.yaml.in/yaml/v3"
)

const (
	managedDiskMarker   = "mach-agent-instance"
	legacyAgentMarker   = "mach-legacy-agent"
	cloneCapabilityFile = "mach-clone-capability"
	cloneCapability     = "seed-identity-v1\n"
	hostShareMarker     = "mach-share-users"
	seedStampFile       = "mach-seed-stamp"
)

// seedFormat changes whenever an existing VM's seed must be rebuilt: the
// guest re-reads user-data on every boot. Format 2 moved the agent out of
// user-data into its own seed file.
const seedFormat = "seed-v2"

const hostUsersMount = `[Unit]
Description=Mach host Users directory

[Mount]
What=mach_share
Where=/Users
Type=virtiofs
`

const guestAgentService = `[Unit]
Description=Mach guest agent
DefaultDependencies=no
After=local-fs.target systemd-binfmt.service
Conflicts=shutdown.target
Before=shutdown.target
%s
[Service]
ExecStartPre=-/usr/local/libexec/mach-enable-rosetta
ExecStart=/usr/local/libexec/mach-agent-launch %s
Restart=on-failure

[Install]
WantedBy=multi-user.target
`

// consoleLogService mirrors the guest journal (which includes kernel messages)
// to the Virtio console so the host's console.log explains failed boots. The
// journal is replayed from the start of the boot, so late starts lose nothing.
const consoleLogService = `[Unit]
Description=Mirror the system journal to the host console log
DefaultDependencies=no
After=systemd-journald.service
Conflicts=shutdown.target
Before=shutdown.target

[Service]
ExecStartPre=-/sbin/modprobe virtio_console
ExecStartPre=/bin/sh -c 'for _ in $(seq 1 100); do [ -c /dev/hvc0 ] && exit 0; sleep 0.1; done; exit 1'
ExecStart=/bin/sh -c 'exec journalctl -b -n all -f --no-pager -o short-monotonic > /dev/hvc0'
Restart=on-failure
RestartSec=2

[Install]
WantedBy=sysinit.target
`

const launchGuestAgent = `#!/bin/sh
set -eu
user=$1
mountpoint=/run/mach-cidata
device=
for _ in $(seq 1 30); do
    device=$(blkid -L cidata 2>/dev/null || true)
    if [ -n "$device" ]; then
        break
    fi
    sleep 1
done
if [ -z "$device" ]; then
    echo "Mach cidata device was not found" >&2
    exit 1
fi
mkdir -p "$mountpoint"
if ! timeout --kill-after=1s 5s mount -o ro,nosuid,nodev,noexec "$device" "$mountpoint"; then
    echo "Mach cidata device could not be mounted" >&2
    exit 1
fi
identity=$mountpoint/mach-instance-id
machine_id=$(cat "$identity" 2>/dev/null || true)
if ! printf '%s\n' "$machine_id" | grep -Eq '^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$'; then
    timeout --kill-after=1s 5s umount "$mountpoint" || true
    echo "Mach cidata identity is invalid" >&2
    exit 1
fi
marker=/var/lib/mach/agent-provisioned
mkdir -p "${marker%/*}"
temporary=$marker.tmp.$$
printf '%s\n' "$machine_id" > "$temporary"
chmod 0600 "$temporary"
mv -f "$temporary" "$marker"
# Host shares, best effort: a share the host could not attach is logged and
# skipped so it never keeps the agent down. Each line is "TAG MODE PATH".
if [ -f "$mountpoint/mach-shares" ]; then
    while IFS=' ' read -r tag mode path; do
        case $mode in ro | rw) ;; *) continue ;; esac
        case $path in /*) ;; *) continue ;; esac
        mountpoint -q "$path" 2>/dev/null && continue
        if mkdir -p "$path" 2>/dev/null &&
            timeout --kill-after=1s 5s mount -t virtiofs -o "$mode" "$tag" "$path" 2>/dev/null; then
            continue
        fi
        echo "Mach host share $path is not available" >&2
    done < "$mountpoint/mach-shares"
fi
if ! timeout --kill-after=1s 5s umount "$mountpoint"; then
    echo "Mach cidata device could not be unmounted" >&2
    exit 1
fi
exec /usr/local/bin/mach-agent --machine-id "$machine_id" --user "$user"
`

const enableRosetta = `#!/bin/sh
set -eu
mkdir -p /media/rosetta
if ! mountpoint -q /media/rosetta; then
    /usr/bin/timeout --kill-after=1s 5s mount -t virtiofs rosetta /media/rosetta 2>/dev/null || exit 0
fi
test -x /media/rosetta/rosetta
binfmt=/proc/sys/fs/binfmt_misc
if [ ! -e "$binfmt/register" ]; then
    mount -t binfmt_misc binfmt_misc "$binfmt"
fi
if [ ! -e "$binfmt/rosetta" ]; then
    printf '%s\n' ':rosetta:M::\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x3e\x00:\xff\xff\xff\xff\xff\xfe\xfe\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff:/media/rosetta/rosetta:CF' > "$binfmt/register"
fi
`

func bundledGuestAgent() ([]byte, error) {
	executable, err := currentExecutable()
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, fmt.Errorf("resolve machd executable %s: %w", executable, err)
	}
	directory := filepath.Dir(resolved)
	path := filepath.Join(directory, "mach-agent")
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("locate Linux arm64 guest agent beside machd in %s: %w", directory, err)
	}
	if !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return nil, fmt.Errorf("guest agent %s must be a regular executable under 32 MiB", path)
	}
	agent, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	binary, err := elf.NewFile(bytes.NewReader(agent))
	if err != nil || binary.Machine != elf.EM_AARCH64 || binary.Class != elf.ELFCLASS64 ||
		binary.Data != elf.ELFDATA2LSB || (binary.Type != elf.ET_EXEC && binary.Type != elf.ET_DYN) || binary.Entry == 0 {
		return nil, fmt.Errorf("guest agent %s must be a Linux arm64 ELF executable", path)
	}
	for _, program := range binary.Progs {
		if program.Type == elf.PT_INTERP {
			return nil, fmt.Errorf("guest agent %s must be statically linked", path)
		}
	}
	return agent, nil
}

type cloudFile struct {
	Path        string `yaml:"path"`
	Permissions string `yaml:"permissions"`
	Content     string `yaml:"content"`
	Encoding    string `yaml:"encoding,omitempty"`
}

type guestIdentity struct {
	name string
	uid  uint32
	gid  uint32
}

var localCloudInitModules = []string{
	"migrator", "seed_random", "write-files", "growpart", "resizefs", "disk_setup", "mounts",
	"set_hostname", "update_hostname", "update_etc_hosts", "ca-certs", "rsyslog", "users-groups",
	"ssh", "bootcmd",
}

var guestUserName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,31}$`)

func hostGuestIdentity() (guestIdentity, error) {
	account, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil {
		return guestIdentity{}, fmt.Errorf("look up controller user: %w", err)
	}
	return guestIdentity{name: account.Username, uid: uint32(os.Geteuid()), gid: uint32(os.Getegid())}, nil
}

// seedAgentFile is the guest agent's file name on the NoCloud seed ISO. It is
// kept out of user-data: cloud-init parses and schema-checks user-data on every
// boot, and a base64 agent there cost about 15 s before networking started.
const seedAgentFile = "mach-agent"

const provisionGuestUser = `set -eu
marker=/var/lib/mach/agent-provisioned
machine_id=$1 name=$2 uid=$3 gid=$4
seed=/run/mach-cidata-provision
device=$(blkid -L cidata 2>/dev/null || true)
if [ -n "$device" ]; then
    mkdir -p "$seed"
    if timeout --kill-after=1s 5s mount -o ro,nosuid,nodev,noexec "$device" "$seed"; then
        if [ -f "$seed/` + seedAgentFile + `" ] && ! cmp -s "$seed/` + seedAgentFile + `" /usr/local/bin/mach-agent; then
            install -m 0755 "$seed/` + seedAgentFile + `" /usr/local/libexec/mach-agent.next
        fi
        timeout --kill-after=1s 5s umount "$seed" || true
    fi
fi
if ! getent group "$gid" >/dev/null; then
    groupadd --gid "$gid" "mach-host-$gid"
fi
if ! id "$name" >/dev/null 2>&1; then
    useradd --create-home --no-user-group --uid "$uid" --gid "$gid" --shell /bin/bash -- "$name"
fi
test "$(id -u "$name")" = "$uid"
test "$(id -g "$name")" = "$gid"
if [ -f /usr/local/libexec/mach-agent.next ]; then
    systemctl stop mach-agent.service 2>/dev/null || true
    mv -f /usr/local/libexec/mach-agent.next /usr/local/bin/mach-agent
    systemctl daemon-reload
fi
test -x /usr/local/bin/mach-agent
# SELinux (Fedora): label the agent and helpers from policy (bin_t) so systemd
# runs them unconfined instead of under a stray install/mv label. No-op where
# restorecon is absent (Debian, Ubuntu, NixOS).
if command -v restorecon >/dev/null 2>&1; then
    restorecon -F /usr/local/bin/mach-agent /usr/local/libexec/mach-* \
        /etc/systemd/system/mach-*.service 2>/dev/null || true
fi
# NetworkManager (Fedora) ignores netplan's dhcp-identifier; keep the MAC-based
# client id the host's lease matching relies on.
if [ -d /etc/NetworkManager/conf.d ]; then
    printf '[connection-mach-dhcp]\nmatch-device=*\nipv4.dhcp-client-id=mac\n' > /etc/NetworkManager/conf.d/90-mach-dhcp-mac.conf
fi
systemctl enable --now mach-agent.service
mkdir -p "${marker%/*}"
printf '%s\n' "$machine_id" > "$marker"
`

var seedImageBuilder = buildSeedImage

func buildSeedImage(ctx context.Context, seed, source string) error {
	command := exec.CommandContext(ctx, "/usr/bin/hdiutil", "makehybrid", "-iso", "-joliet", "-default-volume-name", "cidata", "-o", seed, source)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("create cloud-init seed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func agentUserData(id string, identity guestIdentity, shareUsers bool) ([]byte, error) {
	if !guestUserName.MatchString(identity.name) || identity.name == "root" || identity.uid == 0 || identity.gid == 0 {
		return nil, fmt.Errorf("cannot provision guest identity %q (%d:%d)", identity.name, identity.uid, identity.gid)
	}
	config := struct {
		Init  []string    `yaml:"cloud_init_modules"`
		Users []any       `yaml:"users"`
		Files []cloudFile `yaml:"write_files"`
		Boot  [][]string  `yaml:"bootcmd"`
	}{
		Init:  localCloudInitModules,
		Users: []any{},
		Files: []cloudFile{
			{Path: "/usr/local/libexec/mach-enable-rosetta", Permissions: "0755", Content: enableRosetta},
			{Path: "/usr/local/libexec/mach-agent-launch", Permissions: "0755", Content: launchGuestAgent},
			{Path: "/etc/systemd/system/mach-console-log.service", Permissions: "0644", Content: consoleLogService},
		},
		Boot: [][]string{
			{"/bin/sh", "-c", provisionGuestUser, "mach-user", id, identity.name,
				strconv.FormatUint(uint64(identity.uid), 10), strconv.FormatUint(uint64(identity.gid), 10)},
			// Best effort: console capture must never block provisioning.
			{"/bin/sh", "-c", "systemctl daemon-reload; systemctl enable --now mach-console-log.service || true"},
		},
	}
	mountDependency := ""
	if shareUsers {
		mountDependency = "RequiresMountsFor=/Users\n"
		config.Files = append(config.Files, cloudFile{
			Path: "/etc/systemd/system/Users.mount", Permissions: "0644", Content: hostUsersMount,
		})
	}
	config.Files = append(config.Files, cloudFile{
		Path: "/etc/systemd/system/mach-agent.service", Permissions: "0644",
		Content: fmt.Sprintf(guestAgentService, mountDependency, identity.name),
	})
	data, err := yaml.Marshal(config)
	if err != nil {
		return nil, err
	}
	return append([]byte("#cloud-config\n"), data...), nil
}

func agentMetadata(id, name string) ([]byte, error) {
	return yaml.Marshal(map[string]string{
		"instance-id":    id,
		"local-hostname": name,
		"dsmode":         "local",
	})
}

// agentNetworkConfig renders the NoCloud network-config. The NIC must stay
// required for online (no netplan "optional: true"): with the only link
// optional, systemd-networkd-wait-online can never succeed and times out after
// two minutes, holding back network-online.target and with it dockerd, K3s and
// cloud-init's later stages on every boot. The guest agent does not wait for
// network-online, so a VM without DHCP still becomes reachable.
func agentNetworkConfig(networkMAC string) string {
	if networkMAC == "" {
		return "version: 1\nconfig: []\n"
	}
	return fmt.Sprintf(`version: 2
ethernets:
  mach:
    match:
      macaddress: %q
    dhcp4: true
    dhcp-identifier: mac
`, networkMAC)
}

func agentNamedNetworkConfig(networkMAC string, network *networkhelper.Network, address string) string {
	if network == nil || network.Mode == "bridged" {
		return agentNetworkConfig(networkMAC)
	}
	return fmt.Sprintf(`version: 2
ethernets:
  mach:
    match:
      macaddress: %q
    dhcp4: false
    addresses:
      - %q
    gateway4: %q
    nameservers:
      addresses:
        - %q
`, networkMAC, address, network.Gateway.String(), network.Gateway.String())
}

func createAgentSeed(ctx context.Context, directory, id, name string, agent []byte, shares []HostShare, networkMAC string) error {
	return createAgentSeedWithConfig(ctx, directory, id, name, agent, shares, agentNetworkConfig(networkMAC))
}

func createAgentSeedWithConfig(ctx context.Context, directory, id, name string, agent []byte, shares []HostShare, networkConfig string) error {
	started := time.Now()
	if err := writeAgentSeed(ctx, directory, id, name, agent, shares, networkConfig); err != nil {
		return err
	}
	if err := writeHostShares(directory, shares); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, seedStampFile), []byte(seedStamp(agent)), 0o600); err != nil {
		return err
	}
	err := os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600)
	if err != nil {
		logx.From(ctx).Error("seed build failed", "directory", directory, "duration_ms", logx.Ms(time.Since(started)), "error", err)
	}
	return err
}

func createNamedAgentSeed(ctx context.Context, directory, id, name string, agent []byte, shares []HostShare, networkMAC, address string, network networkhelper.Network) error {
	return createAgentSeedWithConfig(ctx, directory, id, name, agent, shares, agentNamedNetworkConfig(networkMAC, &network, address))
}

// seedStamp identifies the seed format and bundled agent a seed was built from.
func seedStamp(agent []byte) string {
	sum := sha256.Sum256(agent)
	return seedFormat + " " + hex.EncodeToString(sum[:]) + "\n"
}

// writeAgentSeed builds directory/cidata.iso.
func writeAgentSeed(ctx context.Context, directory, id, name string, agent []byte, shares []HostShare, networkConfig string) error {
	source, err := os.MkdirTemp(directory, ".cidata-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(source)
	metadata, err := agentMetadata(id, name)
	if err != nil {
		return err
	}
	identity, err := hostGuestIdentity()
	if err != nil {
		return err
	}
	userData, err := agentUserData(id, identity, sharesWritableUsers(shares))
	if err != nil {
		return err
	}
	files := []struct {
		name string
		data []byte
		mode os.FileMode
	}{
		{"meta-data", metadata, 0o600},
		{"mach-instance-id", []byte(id + "\n"), 0o600},
		{"user-data", userData, 0o600},
		{seedAgentFile, agent, 0o755},
		{"network-config", []byte(networkConfig), 0o600},
	}
	if len(shares) > 0 {
		files = append(files, struct {
			name string
			data []byte
			mode os.FileMode
		}{shareTableFile, shareTable(shares), 0o600})
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(source, file.name), file.data, file.mode); err != nil {
			return err
		}
	}
	seed := filepath.Join(directory, "cidata.iso")
	if err := seedImageBuilder(ctx, seed, source); err != nil {
		return err
	}
	if err := validateRawImage(seed); err != nil {
		return fmt.Errorf("validate cloud-init seed: %w", err)
	}
	return nil
}

// refreshAgentSeed rebuilds a managed VM's stopped seed when it predates the
// current seed format or bundled agent, so existing VMs get boot fixes and
// agent updates. The guest applies network-config only on its first boot, so
// the seed's own network-config is kept verbatim. It reports whether the seed
// was rebuilt; the caller must hold the VM's disk lease.
func refreshAgentSeed(ctx context.Context, directory, id, name string, agent []byte) (bool, error) {
	return refreshManagedAgentSeed(ctx, directory, id, name, agent, nil)
}

func refreshManagedAgentSeed(ctx context.Context, directory, id, name string, agent []byte, network *networkhelper.Network) (bool, error) {
	want := seedStamp(agent)
	if stamp, _, err := readRegular(filepath.Join(directory, seedStampFile)); err == nil && string(stamp) == want {
		return false, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	seed := filepath.Join(directory, "cidata.iso")
	identity, err := seedFile(ctx, seed, "mach-instance-id")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(identity)) != id {
		return false, errors.New("seed identity does not match the machine")
	}
	var networkConfig []byte
	if network == nil || network.Mode == "bridged" {
		networkConfig, err = seedFile(ctx, seed, "network-config")
		if err != nil {
			return false, err
		}
	} else {
		marker, markerErr := readMachineNetwork(directory)
		if markerErr != nil {
			return false, markerErr
		}
		networkConfig = []byte(agentNamedNetworkConfig(marker.MAC, network, marker.Address))
	}
	shares, err := ReadHostShares(directory)
	if err != nil {
		return false, err
	}
	staging, err := os.MkdirTemp(directory, ".seed-refresh-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(staging)
	if err := writeAgentSeed(ctx, staging, id, name, agent, shares, string(networkConfig)); err != nil {
		return false, err
	}
	if err := os.Rename(filepath.Join(staging, "cidata.iso"), seed); err != nil {
		return false, err
	}
	return true, atomicWrite(filepath.Join(directory, seedStampFile), []byte(want), 0o600)
}

// seedFile reads one file from a cidata ISO.
func seedFile(ctx context.Context, seed, name string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, "/usr/bin/tar", "-xOf", seed, name).Output()
	if err != nil {
		return nil, fmt.Errorf("read %s from cloud-init seed: %w", name, err)
	}
	return output, nil
}
