package control

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestAgentUserData(t *testing.T) {
	agent := []byte{0, 1, 2, 255}
	data, err := agentUserData("fixture-123", agent, guestIdentity{"alice", 501, 20}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("#cloud-config\n")) {
		t.Fatal("missing cloud-config header")
	}
	var config struct {
		Init  []string    `yaml:"cloud_init_modules"`
		Users []any       `yaml:"users"`
		Files []cloudFile `yaml:"write_files"`
		Boot  [][]string  `yaml:"bootcmd"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config.Users == nil || len(config.Users) != 0 || len(config.Files) != 5 || len(config.Boot) != 2 ||
		len(config.Init) == 0 || config.Init[len(config.Init)-1] != "bootcmd" {
		t.Fatalf("unexpected provisioning config: %+v", config)
	}
	files := make(map[string]cloudFile, len(config.Files))
	for _, file := range config.Files {
		files[file.Path] = file
	}
	if !strings.Contains(files["/etc/systemd/system/mach-console-log.service"].Content, "/dev/hvc0") {
		t.Fatal("console mirror unit must write to the Virtio console")
	}
	binary := files["/usr/local/libexec/mach-agent.next"]
	rosettaScript := files["/usr/local/libexec/mach-enable-rosetta"]
	launcher := files["/usr/local/libexec/mach-agent-launch"]
	service := files["/etc/systemd/system/mach-agent.service"]
	if rosettaScript.Path != "/usr/local/libexec/mach-enable-rosetta" || rosettaScript.Permissions != "0755" ||
		!strings.Contains(rosettaScript.Content, "/media/rosetta/rosetta:CF") ||
		!strings.Contains(rosettaScript.Content, "/usr/bin/timeout --kill-after=1s 5s mount -t virtiofs rosetta") ||
		!strings.Contains(service.Content, "ExecStartPre=-"+rosettaScript.Path) {
		t.Fatalf("invalid Rosetta setup: %+v", rosettaScript)
	}
	decoded, err := base64.StdEncoding.DecodeString(binary.Content)
	if err != nil || !bytes.Equal(decoded, agent) || binary.Encoding != "b64" ||
		binary.Path != "/usr/local/libexec/mach-agent.next" || binary.Permissions != "0755" {
		t.Fatalf("invalid agent payload: %+v, %v", binary, err)
	}
	if launcher.Permissions != "0755" ||
		!strings.Contains(launcher.Content, "blkid -L cidata") ||
		!strings.Contains(launcher.Content, "mach-instance-id") ||
		!strings.Contains(launcher.Content, "grep -Eq '^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$'") ||
		!strings.Contains(launcher.Content, `exec /usr/local/bin/mach-agent --machine-id "$machine_id" --user "$user"`) ||
		!strings.Contains(service.Content, "ExecStart=/usr/local/libexec/mach-agent-launch alice") ||
		!strings.Contains(service.Content, "DefaultDependencies=no") ||
		!strings.Contains(service.Content, "Conflicts=shutdown.target") ||
		!strings.Contains(service.Content, "Before=shutdown.target") ||
		!strings.Contains(strings.Join(config.Boot[0], " "), "systemctl enable --now mach-agent.service") ||
		!strings.Contains(strings.Join(config.Boot[0], " "), "if [ -f /usr/local/libexec/mach-agent.next ]; then") ||
		!strings.Contains(strings.Join(config.Boot[0], " "), "systemctl stop mach-agent.service") ||
		!strings.Contains(strings.Join(config.Boot[0], " "), "mv -f /usr/local/libexec/mach-agent.next /usr/local/bin/mach-agent") ||
		!strings.Contains(strings.Join(config.Boot[0], " "), "marker=/var/lib/mach/agent-provisioned") ||
		!strings.Contains(strings.Join(config.Boot[0], " "), `printf '%s\n' "$machine_id" > "$marker"`) ||
		!strings.HasSuffix(strings.Join(config.Boot[0], " "), "mach-user fixture-123 alice 501 20") {
		t.Fatalf("invalid service setup: %+v", config)
	}
}

func TestAgentUserDataSharesUsersOnlyWhenRequested(t *testing.T) {
	for _, share := range []bool{false, true} {
		data, err := agentUserData("fixture-123", []byte("agent"), guestIdentity{"alice", 501, 20}, share)
		if err != nil {
			t.Fatal(err)
		}
		var config struct {
			Files []cloudFile `yaml:"write_files"`
		}
		if err := yaml.Unmarshal(data, &config); err != nil {
			t.Fatal(err)
		}
		files := make(map[string]string, len(config.Files))
		for _, file := range config.Files {
			files[file.Path] = file.Content
		}
		mount := files["/etc/systemd/system/Users.mount"]
		service := files["/etc/systemd/system/mach-agent.service"]
		if (mount != "") != share || strings.Contains(service, "RequiresMountsFor=/Users") != share {
			t.Fatalf("share=%t: unexpected mount or service dependency", share)
		}
		if share && (!strings.Contains(mount, "What=mach_share") || !strings.Contains(mount, "Type=virtiofs")) {
			t.Fatal("mount must use the worker's VirtioFS tag")
		}
	}
}

func TestAgentUserDataRejectsInvalidGuestIdentities(t *testing.T) {
	for _, identity := range []guestIdentity{
		{"root", 501, 20},
		{"alice", 0, 20},
		{"alice", 501, 0},
		{"alice\nEnvironment=OTHER=value", 501, 20},
	} {
		if _, err := agentUserData("fixture-123", nil, identity, false); err == nil {
			t.Errorf("accepted invalid identity %+v", identity)
		}
	}
}

func TestAgentMetadataUsesLocalNoCloudMode(t *testing.T) {
	data, err := agentMetadata("fixture-123", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]string
	if err := yaml.Unmarshal(data, &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata["instance-id"] != "fixture-123" || metadata["local-hostname"] != "fixture" || metadata["dsmode"] != "local" {
		t.Fatalf("unexpected NoCloud metadata: %#v", metadata)
	}
}
