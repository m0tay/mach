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
	data, err := agentUserData("fixture-123", agent, false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("#cloud-config\n")) {
		t.Fatal("missing cloud-config header")
	}
	var config struct {
		Files []cloudFile `yaml:"write_files"`
		Run   [][]string  `yaml:"runcmd"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Files) != 2 || len(config.Run) != 2 {
		t.Fatalf("unexpected provisioning config: %+v", config)
	}
	binary, service := config.Files[0], config.Files[1]
	decoded, err := base64.StdEncoding.DecodeString(binary.Content)
	if err != nil || !bytes.Equal(decoded, agent) || binary.Encoding != "b64" ||
		binary.Path != "/usr/local/bin/mach-agent" || binary.Permissions != "0755" {
		t.Fatalf("invalid agent payload: %+v, %v", binary, err)
	}
	if !strings.Contains(service.Content, "ExecStart=/usr/local/bin/mach-agent --machine-id fixture-123 --user mach") ||
		strings.Join(config.Run[1], " ") != "systemctl enable --now mach-agent.service" {
		t.Fatalf("invalid service setup: %+v", config)
	}
}

func TestAgentUserDataSharesUsersOnlyWhenRequested(t *testing.T) {
	for _, share := range []bool{false, true} {
		data, err := agentUserData("fixture-123", []byte("agent"), share)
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
