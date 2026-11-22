package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestControllerOwnsMachineMetadataLifecycle(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "prepared.raw")
	payload := make([]byte, 1024)
	copy(payload, "prepared-source")
	if err := os.WriteFile(source, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	created, err := s.CreateMachine(context.Background(), &api.CreateMachineRequest{
		Name: "fixture-one", Distro: "debian", Image: source, Cpus: 2, MemoryMib: 1024,
	})
	if err != nil || created.GetOperation().GetState() != "stopped" {
		t.Fatalf("create machine: %+v, %v", created, err)
	}
	state, err := legacy.Load(root)
	if err != nil || len(state.Machines) != 1 || state.Machines[0].Config.Name != "fixture-one" || state.Machines[0].Config.Distro != "debian" || state.Config.DefaultMachine != "fixture-one" {
		t.Fatalf("created state: %+v, %v", state, err)
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != string(payload) {
		t.Fatalf("prepared source changed: %v", err)
	}
	if _, err := s.SetDefaultMachine(context.Background(), &api.SetDefaultMachineRequest{Name: state.Machines[0].ID}); err != nil {
		t.Fatalf("set default by id: %v", err)
	}
	pidPath := filepath.Join(state.Machines[0].Directory, "pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMachine(context.Background(), &api.DeleteMachineRequest{Name: "fixture-one"}); status.Code(err) != codes.Aborted {
		t.Fatalf("delete machine with active Rust PID: %v", err)
	}
	if err := os.Remove(pidPath); err != nil {
		t.Fatal(err)
	}
	lease, err := lockPersistentWorker(root, state.Machines[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	// A restarted controller has no in-memory worker entry.
	replacement := &server{root: root}
	if _, err := replacement.DeleteMachine(t.Context(), &api.DeleteMachineRequest{Name: "fixture-one"}); status.Code(err) != codes.Aborted {
		t.Fatalf("delete machine while old worker holds lease: %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteMachine(context.Background(), &api.DeleteMachineRequest{Name: "fixture-one"})
	if err != nil || deleted.GetOperation().GetState() != "deleted" {
		t.Fatalf("delete machine: %+v, %v", deleted, err)
	}
	if _, err := os.Stat(filepath.Join(root, "migration-rollback-blocked")); err != nil {
		t.Fatalf("deletion must write the rollback guard: %v", err)
	}
	state, err = legacy.Load(root)
	if err != nil || len(state.Machines) != 0 || state.Config.DefaultMachine != "" {
		t.Fatalf("deleted state: %+v, %v", state, err)
	}
}

func TestMachineMetadataGuards(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(source, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	for _, request := range []*api.CreateMachineRequest{
		{Name: "../escape", Image: source},
		{Name: "mach-system", Image: source},
		{Name: "fixture", Image: filepath.Join(root, "missing.raw")},
	} {
		if _, err := s.CreateMachine(context.Background(), request); status.Code(err) != codes.InvalidArgument && status.Code(err) != codes.FailedPrecondition {
			t.Errorf("request %+v was not rejected safely: %v", request, err)
		}
	}
}

func TestCreatePreservesLegacyJSONConfiguration(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(configPath, []byte(`{"docker":{"socket_path":"custom.sock"},"k8s":{"port":12345},"extra":{"integer":9007199254740993}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}

	s := &server{root: root}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "first", Image: image}); err != nil {
		t.Fatal(err)
	}
	state, err := legacy.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if state.Config.DefaultMachine != "first" || state.Config.Docker.SocketPath != "custom.sock" || state.Config.K3s.Port != 12345 {
		t.Fatalf("legacy configuration changed unexpectedly: %+v", state.Config)
	}
	data, err := os.ReadFile(configPath)
	if err != nil || !strings.Contains(string(data), "9007199254740993") {
		t.Fatalf("unknown JSON field lost or changed: %s, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "config.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created a YAML file shadowing JSON: %v", err)
	}
	for _, rollback := range []bool{false, true} {
		result, err := s.Migrate(t.Context(), &api.MigrateRequest{Rollback: rollback})
		if err != nil || !result.GetChanged() {
			t.Fatalf("migration rollback=%t: %v, %v", rollback, result, err)
		}
		state, err := legacy.Load(root)
		if err != nil || state.Config.DefaultMachine != "first" || state.Config.K3s.Port != 12345 {
			t.Fatalf("read config after rollback=%t: %+v, %v", rollback, state.Config, err)
		}
	}
	restored, err := os.ReadFile(configPath)
	if err != nil || string(restored) != string(data) {
		t.Fatalf("migration or rollback changed legacy JSON: %s, %v", restored, err)
	}
}

func TestMachineLifecycleUsesConfiguredDirectory(t *testing.T) {
	root := t.TempDir()
	machinesDir := filepath.Join(root, "custom-machines")
	config := fmt.Sprintf("machines_dir: %q\ndefault_cpus: 4\ndefault_memory_mb: 3072\ndefault_memory_mib: 4096\ndefault_disk_gb: 2\n", machinesDir)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "custom", Image: image}); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(machinesDir, "custom")
	resolved, err := s.GetMachine(t.Context(), &api.GetMachineRequest{})
	if err != nil || resolved.GetMachine().GetName() != "custom" {
		t.Fatalf("resolve default VM: %v, %v", resolved, err)
	}
	machine := resolved.GetMachine()
	if machine.GetCpus() != 4 || machine.GetMemoryMib() != 4096 || machine.GetDiskGib() != 2 {
		t.Fatalf("VM did not inherit preferred resource defaults: %v", machine)
	}
	if info, err := os.Stat(filepath.Join(directory, "disk.raw")); err != nil || info.Size() != 2<<30 {
		t.Fatalf("created disk size: %v, %v", info, err)
	}
	alias := filepath.Join(machinesDir, "alias")
	if err := os.Symlink(directory, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMachine(t.Context(), &api.DeleteMachineRequest{Name: "custom"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("delete through alias: %v", err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMachine(t.Context(), &api.DeleteMachineRequest{Name: "custom"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("machine directory still exists: %v", err)
	}
}
