package control

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestExportImportMachineDiskRoundTrip(t *testing.T) {
	sourceRoot := t.TempDir()
	prepared := filepath.Join(t.TempDir(), "prepared.raw")
	payload := make([]byte, 4096)
	copy(payload, "export-import-round-trip")
	if err := os.WriteFile(prepared, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	sourceServer := &server{root: sourceRoot}
	if _, err := sourceServer.CreateMachine(t.Context(), &api.CreateMachineRequest{
		Name: "source", Distro: "debian", Image: prepared, Cpus: 3, MemoryMib: 3072, Isolated: true,
	}); err != nil {
		t.Fatal(err)
	}
	exportPath := filepath.Join(t.TempDir(), "source.raw")
	result, err := sourceServer.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "source", Destination: exportPath})
	if err != nil || result.GetOperation().GetState() != "exported" {
		t.Fatalf("export: %+v, %v", result, err)
	}
	exported, err := os.ReadFile(exportPath)
	if err != nil || !bytes.Equal(exported, payload) {
		t.Fatalf("exported disk changed: %v", err)
	}
	if _, err := os.Stat(exportPath + ".mach-meta"); err != nil {
		t.Fatalf("missing export metadata: %v", err)
	}

	previousSeed := createMachineImportSeed
	createMachineImportSeed = func(_ context.Context, directory, id, _ string, _ []byte, shareUsers bool, _ string) error {
		if shareUsers {
			t.Fatal("isolated export unexpectedly enabled host sharing")
		}
		return os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600)
	}
	t.Cleanup(func() { createMachineImportSeed = previousSeed })
	destinationRoot := t.TempDir()
	destinationServer := &server{root: destinationRoot, guestAgent: []byte("agent")}
	imported, err := destinationServer.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: exportPath, Name: "restored"})
	if err != nil || imported.GetOperation().GetState() != "imported" {
		t.Fatalf("import: %+v, %v", imported, err)
	}
	state, err := legacy.Load(destinationRoot)
	if err != nil || len(state.Machines) != 1 {
		t.Fatalf("imported state: %+v, %v", state, err)
	}
	machine := state.Machines[0]
	if machine.Config.Name != "restored" || machine.Config.Distro != "debian" || machine.Config.CPUs != 3 ||
		machine.Config.MemoryMiB != 3072 || !machine.Config.Isolated || state.Config.DefaultMachine != "restored" {
		t.Fatalf("imported metadata: %+v, config %+v", machine, state.Config)
	}
	importedDisk, err := os.Open(filepath.Join(machine.Directory, "disk.raw"))
	if err != nil {
		t.Fatal(err)
	}
	defer importedDisk.Close()
	got := make([]byte, len(payload))
	if _, err := importedDisk.Read(got); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("imported disk changed: %v", err)
	}
	if info, err := importedDisk.Stat(); err != nil || info.Size() != 1<<30 {
		t.Fatalf("imported disk was not expanded to its metadata capacity: %v, %v", info, err)
	}
	if original, err := os.ReadFile(exportPath); err != nil || !bytes.Equal(original, payload) {
		t.Fatalf("import changed its source: %v", err)
	}
}

func TestMachineDiskTransferGuards(t *testing.T) {
	root := t.TempDir()
	disk := filepath.Join(root, "inside.raw")
	if err := os.WriteFile(disk, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("agent")}
	if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: disk, Name: "inside"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("state-root import was not rejected: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.raw")
	if err := os.WriteFile(outside, make([]byte, 513), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: outside, Name: "unaligned"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unaligned import was not rejected: %v", err)
	}
	managedDirectory := filepath.Join(root, "machines", "managed")
	if err := os.MkdirAll(managedDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	managedDisk := filepath.Join(managedDirectory, "disk.raw")
	if err := os.WriteFile(managedDisk, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias.raw")
	if err := os.Link(managedDisk, alias); err != nil {
		t.Fatal(err)
	}
	data, err := yaml.Marshal(legacy.Machine{ID: "managed-id", Directory: managedDirectory,
		State: legacy.RecordedState{Name: "stopped"}, Config: legacy.MachineConfig{Name: "managed"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managedDirectory, "machine.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: alias, Name: "alias"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("managed-disk hard link was not rejected: %v", err)
	}
}

func TestReadLegacyMachineDiskMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk.raw.mach-meta")
	data := []byte(`{"name":"old","distro":"debian","cpus":4,"memory_mb":4096,"disk_gb":25,"arch":"Aarch64","isolated":false,"is_system":false}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	metadata, err := readMachineDiskMetadata(path)
	if err != nil || metadata.Distro != "debian" || metadata.CPUs != 4 || metadata.MemoryMiB != 4096 || metadata.DiskGiB != 25 || metadata.Architecture != "Aarch64" {
		t.Fatalf("legacy metadata: %+v, %v", metadata, err)
	}
}
