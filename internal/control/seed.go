package control

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

const managedDiskMarker = "mach-agent-instance"

const guestAgentService = `[Unit]
Description=Mach guest agent

[Service]
ExecStart=/usr/local/bin/mach-agent --machine-id %s --user mach
Restart=on-failure

[Install]
WantedBy=multi-user.target
`

func bundledGuestAgent() ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(executable), "mach-agent")
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("locate Linux arm64 guest agent beside machd: %w", err)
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

func agentUserData(id string, agent []byte) ([]byte, error) {
	config := struct {
		Users []any       `yaml:"users"`
		Files []cloudFile `yaml:"write_files"`
		Run   [][]string  `yaml:"runcmd"`
	}{
		Users: []any{"default", map[string]any{"name": "mach", "shell": "/bin/bash", "lock_passwd": true}},
		Files: []cloudFile{
			{Path: "/usr/local/bin/mach-agent", Permissions: "0755", Content: base64.StdEncoding.EncodeToString(agent), Encoding: "b64"},
			{Path: "/etc/systemd/system/mach-agent.service", Permissions: "0644", Content: fmt.Sprintf(guestAgentService, id)},
		},
		Run: [][]string{
			{"systemctl", "daemon-reload"},
			{"systemctl", "enable", "--now", "mach-agent.service"},
		},
	}
	data, err := yaml.Marshal(config)
	if err != nil {
		return nil, err
	}
	return append([]byte("#cloud-config\n"), data...), nil
}

func createAgentSeed(ctx context.Context, directory, id, name string, agent []byte) error {
	source, err := os.MkdirTemp(directory, ".cidata-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(source)
	metadata, err := yaml.Marshal(map[string]string{"instance-id": id, "local-hostname": name})
	if err != nil {
		return err
	}
	userData, err := agentUserData(id, agent)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(source, "meta-data"), metadata, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(source, "user-data"), userData, 0o600); err != nil {
		return err
	}
	// The staged managed worker has no network attachment yet.
	if err := os.WriteFile(filepath.Join(source, "network-config"), []byte("version: 1\nconfig: []\n"), 0o600); err != nil {
		return err
	}
	seed := filepath.Join(directory, "cidata.iso")
	command := exec.CommandContext(ctx, "/usr/bin/hdiutil", "makehybrid", "-iso", "-joliet", "-default-volume-name", "cidata", "-o", seed, source)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("create cloud-init seed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if err := validateRawImage(seed); err != nil {
		return fmt.Errorf("validate cloud-init seed: %w", err)
	}
	return os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600)
}
