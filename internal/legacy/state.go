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
	RestoreVMs       bool         `json:"restore_vms" yaml:"restore_vms"`
	BootConcurrency  uint32       `json:"boot_concurrency" yaml:"boot_concurrency"`
	DefaultCPUs      uint32       `json:"default_cpus" yaml:"default_cpus"`
	DefaultMemoryMiB uint64       `json:"default_memory_mib" yaml:"default_memory_mib"`
	DefaultMemoryMB  uint64       `json:"default_memory_mb" yaml:"default_memory_mb"`
	DefaultDiskGiB   uint64       `json:"default_disk_gib" yaml:"default_disk_gib"`
	DefaultDiskGB    uint64       `json:"default_disk_gb" yaml:"default_disk_gb"`
	DefaultDistro    string       `json:"default_distro" yaml:"default_distro"`
	ShareUsers       bool         `json:"share_users" yaml:"share_users"`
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
	// Broken lists machine directories whose descriptor cannot be read. They
	// are kept out of Machines so one damaged VM cannot hide the others.
	Broken []BrokenMachine
}

// BrokenMachine is a machine directory with an unreadable or incomplete
// descriptor. Name is the directory name, which is the VM name Mach created.
type BrokenMachine struct {
	Name, Directory string
	Err             error
}

// FindBroken returns the broken machine whose directory name is name.
func (s State) FindBroken(name string) (BrokenMachine, bool) {
	for _, broken := range s.Broken {
		if strings.EqualFold(broken.Name, name) {
			return broken, true
		}
	}
	return BrokenMachine{}, false
}

var ErrConfigPathOutsideRoot = errors.New("configured path is outside state root")

// Load reads the metadata snapshot. YAML takes precedence over JSON. An
// invalid machine descriptor is reported in State.Broken, so callers cannot
// mistake an incomplete inventory for an empty one, while the other machines
// stay usable. An unreadable config or machines directory is still an error.
func Load(root string) (State, error) {
	state := State{Config: Config{Rosetta: true, RestoreVMs: true, BootConcurrency: 3, DataDir: root, MachinesDir: filepath.Join(root, "machines")}}
	if err := readMetadata(root, "config", &state.Config); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return State{}, err
	}
	if state.Config.DataDir == "" {
		state.Config.DataDir = root
	}
	if state.Config.MachinesDir == "" {
		state.Config.MachinesDir = filepath.Join(root, "machines")
	}
	var err error
	if state.Config.DataDir, err = configuredPath(root, state.Config.DataDir, "data_dir"); err != nil {
		return State{}, err
	}
	if state.Config.MachinesDir, err = configuredPath(root, state.Config.MachinesDir, "machines_dir"); err != nil {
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
			state.Broken = append(state.Broken, BrokenMachine{Name: directory.Name(), Directory: dir, Err: err})
			continue
		}
		if machine.ID == "" || machine.Config.Name == "" || machine.State.Name == "" {
			state.Broken = append(state.Broken, BrokenMachine{Name: directory.Name(), Directory: dir,
				Err: fmt.Errorf("%s: machine descriptor is missing its id, name, or state", dir)})
			continue
		}
		state.Machines = append(state.Machines, machine)
	}
	return state, nil
}

func configuredPath(root, configured, field string) (string, error) {
	if configured == "" {
		return configured, nil
	}
	candidate := configured
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	candidate = filepath.Clean(candidate)
	resolvedRoot, err := evalExistingPath(root)
	if err != nil {
		return "", err
	}
	resolvedCandidate, err := evalExistingPath(candidate)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(resolvedRoot, resolvedCandidate)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("%w: config.yaml %s %s is outside state root %s; refusing to use another installation's %s (edit or remove %s)",
			ErrConfigPathOutsideRoot, field, candidate, resolvedRoot, strings.TrimSuffix(field, "_dir"), field)
	}
	return candidate, nil
}

func evalExistingPath(path string) (string, error) {
	var suffix []string
	for current := filepath.Clean(path); ; current = filepath.Dir(current) {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for index := len(suffix) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, suffix[index])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		suffix = append(suffix, filepath.Base(current))
	}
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
