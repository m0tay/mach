package control

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type captureLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func hasLogMessage(h *captureLogHandler, message string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, record := range h.records {
		if record.Message == message {
			return true
		}
	}
	return false
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func TestControllerOwnsMachineMetadataLifecycle(t *testing.T) {
	handler := &captureLogHandler{}
	previous := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(previous) })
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
	handler.mu.Lock()
	seenBegin, seenStep, seenDone := false, false, false
	for _, record := range handler.records {
		switch record.Message {
		case "create begin":
			seenBegin = true
		case "create step":
			seenStep = true
		case "create done":
			seenDone = true
			var duration slog.Value
			record.Attrs(func(attr slog.Attr) bool {
				if attr.Key == "duration_ms" {
					duration = attr.Value
				}
				return true
			})
			if duration.Kind() != slog.KindFloat64 {
				t.Error("create done lacks duration_ms")
			}
		}
	}
	if !seenBegin || !seenStep || !seenDone {
		t.Fatalf("create lifecycle logs: begin=%v step=%v done=%v", seenBegin, seenStep, seenDone)
	}
	handler.mu.Unlock()

	oldDebug, oldWarn, oldHeld := metadataLockDebugAfter, metadataLockWarnAfter, metadataHeldWarnAfter
	// -1: an uncontended lock can measure a zero wait, which is not > 0.
	metadataLockDebugAfter, metadataLockWarnAfter, metadataHeldWarnAfter = -1, -1, time.Hour
	t.Cleanup(func() {
		metadataLockDebugAfter, metadataLockWarnAfter, metadataHeldWarnAfter = oldDebug, oldWarn, oldHeld
	})
	unlock := s.lockMetadata(t.Context(), "test-lock")
	unlock()
	if !hasLogMessage(handler, "metadata lock wait") {
		t.Error("metadata lock wait warning not logged")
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
		t.Fatalf("delete machine with active PID: %v", err)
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

func TestCloneManagedMachineCreatesIndependentStoppedIdentity(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	payload := make([]byte, 4096)
	copy(payload, "managed-clone-source")
	if err := os.WriteFile(image, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("test-agent")}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{
		Name: "source", Distro: "debian", Image: image, Cpus: 3, MemoryMib: 1536, Isolated: false,
	}); err != nil {
		t.Fatal(err)
	}
	before, err := legacy.Load(root)
	if err != nil || len(before.Machines) != 1 {
		t.Fatalf("load source: %+v, %v", before, err)
	}
	source := before.Machines[0]
	if err := os.WriteFile(filepath.Join(source.Directory, managedDiskMarker), []byte(source.ID), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source.Directory, cloneCapabilityFile), []byte(cloneCapability), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source.Directory, hostShareMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: source.ID, Name: "copy"})
	if err != nil || result.GetOperation().GetResource() != "copy" || result.GetOperation().GetState() != "stopped" {
		t.Fatalf("clone: %+v, %v", result, err)
	}
	after, err := legacy.Load(root)
	if err != nil || len(after.Machines) != 2 || after.Config.DefaultMachine != "source" {
		t.Fatalf("load clone: %+v, %v", after, err)
	}
	var clone legacy.Machine
	for _, machine := range after.Machines {
		if machine.Config.Name == "copy" {
			clone = machine
		}
	}
	if clone.ID == "" || clone.ID == source.ID || clone.State.Name != "stopped" || clone.PID != 0 || clone.IPAddress.IsValid() ||
		clone.Config.CPUs != 3 || clone.Config.MemoryMiB != 1536 || clone.Config.Distro != "debian" {
		t.Fatalf("clone identity or metadata: %+v", clone)
	}
	marker, err := os.ReadFile(filepath.Join(clone.Directory, managedDiskMarker))
	if err != nil || string(marker) != clone.ID {
		t.Fatalf("clone marker: %q, %v", marker, err)
	}
	for _, path := range []string{"cidata.iso", cloneCapabilityFile, hostShareMarker, "machine.yaml", "disk.raw"} {
		if _, err := os.Stat(filepath.Join(clone.Directory, path)); err != nil {
			t.Fatalf("missing clone artifact %s: %v", path, err)
		}
	}
	for _, path := range []string{"efi_vars.bin", managedNetworkFile} {
		if _, err := os.Lstat(filepath.Join(clone.Directory, path)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("clone inherited %s: %v", path, err)
		}
	}
	if err := os.WriteFile(filepath.Join(clone.Directory, "disk.raw"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(source.Directory, "disk.raw"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("clone changed source disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "migration-rollback-blocked")); err != nil {
		t.Fatalf("clone must block unsafe migration rollback: %v", err)
	}
}

func TestCloneMachineRejectsLegacyCollisionAndActiveLease(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("test-agent")}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "source", Image: image}); err != nil {
		t.Fatal(err)
	}
	state, err := legacy.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	source := state.Machines[0]
	if _, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: "source", Name: "legacy-copy"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unmanaged source clone: %v", err)
	}
	if err := os.WriteFile(filepath.Join(source.Directory, managedDiskMarker), []byte(source.ID), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source.Directory, cloneCapabilityFile), []byte(cloneCapability), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: "source", Name: "source"}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("colliding clone: %v", err)
	}
	lease, err := lockPersistentWorker(root, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if _, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: "source", Name: "leased-copy"}); status.Code(err) != codes.Aborted {
		t.Fatalf("leased source clone: %v", err)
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

func TestRenameMachine(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("test-agent")}
	for _, name := range []string{"alpha", "beta"} {
		if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: name, Image: image}); err != nil {
			t.Fatal(err)
		}
	}
	before, err := legacy.Load(root)
	if err != nil || before.Config.DefaultMachine != "alpha" {
		t.Fatalf("setup: %+v, %v", before, err)
	}
	var alphaID string
	for _, m := range before.Machines {
		if m.Config.Name == "alpha" {
			alphaID = m.ID
		}
	}
	rename := func(name, newName string) codes.Code {
		_, err := s.RenameMachine(t.Context(), &api.RenameMachineRequest{Name: name, NewName: newName})
		return status.Code(err)
	}
	for _, c := range []struct {
		name, newName string
		want          codes.Code
	}{
		{"alpha", "Bad_Name", codes.InvalidArgument},
		{"alpha", "-bad", codes.InvalidArgument},
		{"alpha", "beta", codes.AlreadyExists},
		{"alpha", "alpha", codes.AlreadyExists},
		{"alpha", "mach-system", codes.FailedPrecondition},
		{"missing", "gamma", codes.NotFound},
	} {
		if got := rename(c.name, c.newName); got != c.want {
			t.Errorf("rename %s -> %s: got %v, want %v", c.name, c.newName, got, c.want)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "machines", "mach-system"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "machines", "mach-system", "machine.yaml"),
		[]byte("id: sys-id\nconfig:\n  name: mach-system\n  system: true\nstate:\n  state: stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := rename("mach-system", "gamma"); got != codes.FailedPrecondition {
		t.Errorf("system rename: %v", got)
	}
	lease, err := lockPersistentWorker(root, alphaID)
	if err != nil {
		t.Fatal(err)
	}
	if got := rename("alpha", "gamma"); got != codes.Aborted {
		t.Errorf("leased rename: %v", got)
	}
	lease.Close()
	s.workers.byID = map[string]*managedWorker{alphaID: &managedWorker{ready: true}}
	if got := rename("alpha", "gamma"); got != codes.FailedPrecondition {
		t.Errorf("running rename: %v", got)
	}
	delete(s.workers.byID, alphaID)
	if got := rename(alphaID, "Gamma"); got != codes.OK {
		t.Fatalf("rename: %v", got)
	}
	after, err := legacy.Load(root)
	if err != nil || after.Config.DefaultMachine != "gamma" {
		t.Fatalf("default pointer: %+v, %v", after.Config, err)
	}
	found := false
	for _, m := range after.Machines {
		if m.Config.Name == "gamma" {
			found = m.ID == alphaID && filepath.Base(m.Directory) == "gamma"
		}
		if m.Config.Name == "alpha" {
			t.Errorf("old name still present: %+v", m)
		}
	}
	if !found {
		t.Fatalf("renamed machine missing or ID changed: %+v", after.Machines)
	}
	if _, err := os.Stat(filepath.Join(root, "machines", "alpha")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old directory remains: %v", err)
	}
	// Renaming a non-default machine leaves the default pointer alone.
	if got := rename("beta", "delta"); got != codes.OK {
		t.Fatalf("rename beta: %v", got)
	}
	if after, _ = legacy.Load(root); after.Config.DefaultMachine != "gamma" {
		t.Fatalf("default changed: %q", after.Config.DefaultMachine)
	}
}
