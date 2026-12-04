// Package legacy reads metadata produced by the Rust runtime.
package legacy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type DockerConfig struct {
	Enabled    *bool  `json:"enabled" yaml:"enabled"`
	SocketPath string `json:"socket_path" yaml:"socket_path"`
}

type K3sConfig struct {
	Port uint16 `json:"port" yaml:"port"`
}

type Config struct {
	Rosetta          bool         `json:"rosetta" yaml:"rosetta"`
	DNSEnabled       bool         `json:"dns.enabled" yaml:"dns.enabled"`
	DefaultCPUs      uint32       `json:"default_cpus" yaml:"default_cpus"`
	DefaultMemoryMiB uint64       `json:"default_memory_mib" yaml:"default_memory_mib"`
	DefaultMemoryMB  uint64       `json:"default_memory_mb" yaml:"default_memory_mb"`
	DefaultDiskGiB   uint64       `json:"default_disk_gib" yaml:"default_disk_gib"`
	DefaultDiskGB    uint64       `json:"default_disk_gb" yaml:"default_disk_gb"`
	Docker           DockerConfig `json:"docker" yaml:"docker"`
	K3s              K3sConfig    `json:"k8s" yaml:"k8s"`
	DataDir          string       `json:"data_dir" yaml:"data_dir"`
	DefaultMachine   string       `json:"default_machine" yaml:"default_machine"`
	MachinesDir      string       `json:"machines_dir" yaml:"machines_dir"`
}

type MachineConfig struct {
	Name         string `json:"name" yaml:"name"`
	Distro       string `json:"distro" yaml:"distro"`
	Architecture string `json:"arch" yaml:"arch"`
	CPUs         uint32 `json:"cpus" yaml:"cpus"`
	MemoryMiB    uint64 `json:"memory_mb" yaml:"memory_mb"`
	DiskGiB      uint64 `json:"disk_gb" yaml:"disk_gb"`
	Isolated     bool   `json:"isolated" yaml:"isolated"`
	System       bool   `json:"is_system" yaml:"is_system"`
}

type RecordedState struct {
	Name    string `json:"state" yaml:"state"`
	Message string `json:"message" yaml:"message"`
}

// Machine describes a disk and its last recorded runtime state. A PID or IP
// from a descriptor may be stale.
type Machine struct {
	ID        string        `json:"id" yaml:"id"`
	Config    MachineConfig `json:"config" yaml:"config"`
	State     RecordedState `json:"state" yaml:"state"`
	CreatedAt time.Time     `json:"created_at" yaml:"created_at"`
	IPAddress netip.Addr    `json:"ip_address" yaml:"ip_address"`
	PID       uint32        `json:"pid" yaml:"pid"`
	Directory string        `json:"-" yaml:"-"`
}

func (m Machine) IsSystem() bool {
	switch m.Config.Name {
	case "mach-system", "mach-docker", "mach-k8s", "mach-kubernetes":
		return true
	default:
		return m.Config.System
	}
}

type State struct {
	Config   Config
	Machines []Machine
}

// Load reads the metadata snapshot. YAML takes precedence over JSON. An
// invalid descriptor is reported so callers cannot mistake an incomplete
// inventory for an empty one.
func Load(root string) (State, error) {
	state := State{Config: Config{Rosetta: true, DataDir: root, MachinesDir: filepath.Join(root, "machines")}}
	if err := readMetadata(root, "config", &state.Config); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return State{}, err
	}

	directories, err := os.ReadDir(state.Config.MachinesDir)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return State{}, err
	}
	for _, directory := range directories {
		if !directory.IsDir() && directory.Type()&os.ModeSymlink == 0 {
			continue
		}
		dir := filepath.Join(state.Config.MachinesDir, directory.Name())
		if directory.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return State{}, err
			}
			if !info.IsDir() {
				continue
			}
		}
		machine := Machine{Directory: dir}
		if err := readMetadata(dir, "machine", &machine); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return State{}, err
		}
		if machine.ID == "" || machine.Config.Name == "" || machine.State.Name == "" {
			return State{}, fmt.Errorf("%s: machine descriptor is missing its id, name, or state", dir)
		}
		state.Machines = append(state.Machines, machine)
	}
	return state, nil
}

func readMetadata(dir, stem string, value any) error {
	path := filepath.Join(dir, stem+".yaml")
	data, err := os.ReadFile(path)
	decode := yaml.Unmarshal
	if errors.Is(err, fs.ErrNotExist) {
		path = filepath.Join(dir, stem+".json")
		data, err = os.ReadFile(path)
		decode = json.Unmarshal
	}
	if err != nil {
		return err
	}
	if stem == "config" && strings.TrimSpace(string(data)) == "" {
		return nil
	}
	if err := decode(data, value); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
