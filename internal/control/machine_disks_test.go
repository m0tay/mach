package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestCopyOpenFileCloneDigest(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "source.raw")
	if err := os.WriteFile(sourcePath, []byte("clone me"), 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target := filepath.Join(t.TempDir(), "target.raw")
	digest, err := copyOpenFile(t.Context(), source, target)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("clone me"))
	if digest != hex.EncodeToString(want[:]) {
		t.Fatalf("digest = %q, want %x", digest, want)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, []byte("clone me")) {
		t.Fatalf("cloned data = %q, error %v", got, err)
	}
}

func TestCopyOpenFileSparseFallback(t *testing.T) {
	previousClone := cloneOpenFile
	cloneOpenFile = func(*os.File, string) error { return unix.ENOTSUP }
	t.Cleanup(func() { cloneOpenFile = previousClone })

	sourcePath := filepath.Join(t.TempDir(), "source.raw")
	sourceFile, err := os.OpenFile(sourcePath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	const size = int64(64 << 20)
	if err := sourceFile.Truncate(size); err != nil {
		sourceFile.Close()
		t.Fatal(err)
	}
	for offset, data := range map[int64][]byte{0: []byte("begin"), 32 << 20: []byte("middle")} {
		if _, err := sourceFile.WriteAt(data, offset); err != nil {
			sourceFile.Close()
			t.Fatal(err)
		}
	}
	if err := sourceFile.Sync(); err != nil {
		sourceFile.Close()
		t.Fatal(err)
	}
	naive := sha256.New()
	if _, err := sourceFile.Seek(0, 0); err != nil {
		sourceFile.Close()
		t.Fatal(err)
	}
	if _, err := io.Copy(naive, sourceFile); err != nil {
		sourceFile.Close()
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target.raw")
	digest, err := copyOpenFile(t.Context(), sourceFile, target)
	sourceFile.Close()
	if err != nil {
		t.Fatal(err)
	}
	if digest != hex.EncodeToString(naive.Sum(nil)) {
		t.Fatalf("digest = %q, want %x", digest, naive.Sum(nil))
	}
	sourceBytes, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	targetBytes, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(targetBytes, sourceBytes) {
		t.Fatal("sparse copy differs from source")
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || uint64(stat.Blocks)*512 >= uint64(info.Size())/2 {
		t.Fatalf("sparse copy allocated too much: stat=%#v size=%d", stat, info.Size())
	}
}

func TestCopyOpenFileCancellationCleansTarget(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "source.raw")
	if err := os.WriteFile(sourcePath, []byte("cancel me"), 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	ctx, cancel := context.WithCancel(t.Context())
	previousClone := cloneOpenFile
	cloneOpenFile = func(_ *os.File, target string) error {
		if err := os.WriteFile(target, []byte("partial"), 0o600); err != nil {
			return err
		}
		cancel()
		return nil
	}
	t.Cleanup(func() { cloneOpenFile = previousClone })
	target := filepath.Join(t.TempDir(), "target.raw")
	if _, err := copyOpenFile(ctx, source, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("copy error = %v, want cancellation", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled copy target = %v, want absent", err)
	}
}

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
	createMachineImportSeed = func(_ context.Context, directory, id, _ string, _ []byte, shares []HostShare, _ string) error {
		if len(shares) > 0 {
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
