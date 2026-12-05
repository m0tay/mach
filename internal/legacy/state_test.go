package legacy

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRustFixturesReadOnly(t *testing.T) {
	root := t.TempDir()
	fixture := filepath.Join("..", "..", "tests", "fixtures", "rust-v0.15.0")
	files := map[string]string{
		"config.yaml":                         "config.yaml",
		"machines/baseline-user/machine.yaml": "machine.yaml",
		"machines/mach-system/machine.json":   "machine.json",
	}
	for target, source := range files {
		data, err := os.ReadFile(filepath.Join(fixture, source))
		if err != nil {
			t.Fatal(err)
		}
		writeFixture(t, filepath.Join(root, target), data)
	}

	state, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Machines) != 2 {
		t.Fatalf("expected two machines, got %+v", state.Machines)
	}
	user, system := state.Machines[0], state.Machines[1]
	if user.Config.Name != state.Config.DefaultMachine || user.IsSystem() ||
		user.Config.MemoryMiB != 3072 || user.State.Name != "Stopped" {
		t.Fatalf("unexpected default machine: %+v", user)
	}
	if !system.IsSystem() || system.Config.System || system.Config.MemoryMiB != 5120 ||
		system.Directory != filepath.Join(root, "machines", "mach-system") {
		t.Fatalf("unexpected protected machine: %+v", system)
	}
	for target, source := range files {
		want, err := os.ReadFile(filepath.Join(fixture, source))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(root, target))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("metadata changed at %s: %v", target, err)
		}
	}
	if _, err := os.Stat(filepath.Join(system.Directory, "machine.yaml")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy metadata was rewritten or could not be inspected: %v", err)
	}
}

func TestLoadConfigFormatPrecedence(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "config.json"), []byte(`{"default_machine":"json-vm"}`))
	state, err := Load(root)
	if err != nil || state.Config.DefaultMachine != "json-vm" {
		t.Fatalf("expected legacy JSON config, got %+v, %v", state, err)
	}

	writeFixture(t, filepath.Join(root, "config.yaml"), []byte("default_machine: yaml-vm\n"))
	state, err = Load(root)
	if err != nil || state.Config.DefaultMachine != "yaml-vm" {
		t.Fatalf("expected YAML config, got %+v, %v", state, err)
	}

	writeFixture(t, filepath.Join(root, "config.yaml"), []byte("default_machine: [bad"))
	if _, err := Load(root); err == nil {
		t.Fatal("expected malformed YAML to fail even with valid JSON present")
	}
}

func TestLoadConfiguredMachinesDirStaysInsideRoot(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "custom-machines")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "config.yaml"), []byte("machines_dir: custom-machines\n"))
	state, err := Load(root)
	if err != nil || state.Config.MachinesDir != inside {
		t.Fatalf("relative machines_dir: %q, %v", state.Config.MachinesDir, err)
	}

	absolute := filepath.Join(root, "absolute-machines")
	if err := os.Mkdir(absolute, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "config.yaml"), []byte("machines_dir: "+absolute+"\n"))
	state, err = Load(root)
	if err != nil || state.Config.MachinesDir != absolute {
		t.Fatalf("absolute machines_dir: %q, %v", state.Config.MachinesDir, err)
	}
}

func TestLoadRejectsConfiguredPathOutsideRoot(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	writeFixture(t, filepath.Join(root, "config.yaml"), []byte("machines_dir: "+external+"\n"))
	_, err := Load(root)
	if !errors.Is(err, ErrConfigPathOutsideRoot) {
		t.Fatalf("error = %v, want ErrConfigPathOutsideRoot", err)
	}
	if !strings.Contains(err.Error(), external) || !strings.Contains(err.Error(), root) {
		t.Fatalf("error = %v, want both configured path and state root", err)
	}

	link := filepath.Join(root, "machines-link")
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "config.yaml"), []byte("machines_dir: "+link+"\n"))
	_, err = Load(root)
	if !errors.Is(err, ErrConfigPathOutsideRoot) {
		t.Fatalf("symlink error = %v, want ErrConfigPathOutsideRoot", err)
	}
}

func TestLoadUsesDefaultDirectories(t *testing.T) {
	root := t.TempDir()
	state, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if state.Config.DataDir != root || state.Config.MachinesDir != filepath.Join(root, "machines") {
		t.Fatalf("default directories: data=%q machines=%q", state.Config.DataDir, state.Config.MachinesDir)
	}
}

func TestLoadRejectsConfiguredDataDirOutsideRoot(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	writeFixture(t, filepath.Join(root, "config.yaml"), []byte("data_dir: "+external+"\n"))
	_, err := Load(root)
	if !errors.Is(err, ErrConfigPathOutsideRoot) {
		t.Fatalf("error = %v, want ErrConfigPathOutsideRoot", err)
	}
}

func writeFixture(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMissingRootReturnsEmptyState(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-created-yet")
	state, err := Load(root)
	if err != nil {
		t.Fatalf("Load(missing root) = %v", err)
	}
	if len(state.Machines) != 0 || state.Config.MachinesDir != filepath.Join(root, "machines") {
		t.Fatalf("state = %+v", state.Config)
	}
}
