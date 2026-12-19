package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestImportDockerCopiesStoppedProtectedInfrastructure(t *testing.T) {
	root := canonicalTempDir(t)
	// Rust v0.15 serializes enum states with an initial capital.
	source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "Stopped"})
	descriptorBefore, _ := os.ReadFile(filepath.Join(source, "machine.yaml"))
	diskBefore, _ := os.ReadFile(filepath.Join(source, "disk.raw"))
	efiBefore, _ := os.ReadFile(filepath.Join(source, "efi_vars.bin"))
	stubDockerImportSeed(t, nil)
	s := &server{root: root, guestAgent: []byte("agent")}
	operation, err := s.ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source})
	if err != nil || operation.GetOperation().GetResource() != "mach-system" || operation.GetOperation().GetState() != "imported" {
		t.Fatalf("operation = %v, %v", operation, err)
	}
	target := filepath.Join(root, "machines", "mach-system")
	imported, _, _, err := readDockerImportDescriptor(target)
	if err != nil || imported.ID == "source-id" || imported.State.Name != "stopped" || !imported.IsSystem() {
		t.Fatalf("imported descriptor = %#v, %v", imported, err)
	}
	marker, mode, err := readRegular(filepath.Join(target, dockerImportProvenanceFile))
	if err != nil || mode.Perm() != 0o600 {
		t.Fatalf("provenance mode/read = %v, %v", mode, err)
	}
	var provenance dockerImportProvenance
	if err := json.Unmarshal(marker, &provenance); err != nil {
		t.Fatal(err)
	}
	if provenance.Schema != 1 || provenance.SourceCanonicalPath != source || provenance.SourceDescriptorName != "machine.yaml" ||
		provenance.DestinationID != imported.ID || provenance.SourceDiskSHA256 == "" || provenance.SourceDiskSHA256 != provenance.DestinationDiskSHA256 {
		t.Fatalf("provenance = %#v", provenance)
	}
	if got, _ := os.ReadFile(filepath.Join(target, managedDiskMarker)); string(got) != imported.ID {
		t.Fatalf("managed marker = %q, want %q", got, imported.ID)
	}
	if _, err := os.Stat(filepath.Join(target, cloneCapabilityFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unproven clone capability was written: %v", err)
	}
	efiAfterImport, mode, err := readRegular(filepath.Join(target, "efi_vars.bin"))
	if err != nil || mode.Perm() != 0o600 || !reflect.DeepEqual(efiAfterImport, efiBefore) {
		t.Fatalf("imported EFI state = %q, mode %v, error %v", efiAfterImport, mode, err)
	}
	descriptorAfter, _ := os.ReadFile(filepath.Join(source, "machine.yaml"))
	diskAfter, _ := os.ReadFile(filepath.Join(source, "disk.raw"))
	efiAfter, _ := os.ReadFile(filepath.Join(source, "efi_vars.bin"))
	if !reflect.DeepEqual(descriptorBefore, descriptorAfter) || !reflect.DeepEqual(diskBefore, diskAfter) || !reflect.DeepEqual(efiBefore, efiAfter) {
		t.Fatal("source changed during import")
	}
}

func TestImportDockerAcceptsMissingEFIState(t *testing.T) {
	root := canonicalTempDir(t)
	source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "stopped"})
	if err := os.Remove(filepath.Join(source, "efi_vars.bin")); err != nil {
		t.Fatal(err)
	}
	stubDockerImportSeed(t, nil)
	s := &server{root: root, guestAgent: []byte("agent")}
	if _, err := s.ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "machines", "mach-system", "efi_vars.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source EFI state produced destination file: %v", err)
	}
}

func TestImportDockerRejectsUnsafeOrActiveSource(t *testing.T) {
	for _, test := range []struct {
		name string
		set  func(t *testing.T, root, source string, s *server) string
		code codes.Code
	}{
		{"relative", func(_ *testing.T, _, _ string, _ *server) string { return "relative" }, codes.InvalidArgument},
		{"overlap", func(t *testing.T, root, _ string, _ *server) string {
			return writeDockerImportSourceAt(t, filepath.Join(root, "source"), "mach-system", legacy.RecordedState{Name: "stopped"})
		}, codes.InvalidArgument},
		{"symlink", func(t *testing.T, _, source string, _ *server) string {
			link := filepath.Join(canonicalTempDir(t), "source-link")
			if err := os.Symlink(source, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, codes.InvalidArgument},
		{"descriptor-symlink", func(t *testing.T, _, source string, _ *server) string {
			descriptor := filepath.Join(source, "machine.yaml")
			data, err := os.ReadFile(descriptor)
			if err != nil {
				t.Fatal(err)
			}
			external := filepath.Join(canonicalTempDir(t), "machine.yaml")
			if err := os.WriteFile(external, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(descriptor); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(external, descriptor); err != nil {
				t.Fatal(err)
			}
			return source
		}, codes.InvalidArgument},
		{"disk-symlink", func(t *testing.T, _, source string, _ *server) string {
			disk := filepath.Join(source, "disk.raw")
			external := filepath.Join(canonicalTempDir(t), "disk.raw")
			if err := os.WriteFile(external, make([]byte, 1024), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(disk); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(external, disk); err != nil {
				t.Fatal(err)
			}
			return source
		}, codes.InvalidArgument},
		{"efi-symlink", func(t *testing.T, _, source string, _ *server) string {
			efi := filepath.Join(source, "efi_vars.bin")
			external := filepath.Join(canonicalTempDir(t), "efi_vars.bin")
			if err := os.WriteFile(external, []byte("external EFI state"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(efi); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(external, efi); err != nil {
				t.Fatal(err)
			}
			return source
		}, codes.InvalidArgument},
		{"active-state", func(t *testing.T, _, _ string, _ *server) string {
			return writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "running"})
		}, codes.FailedPrecondition},
		{"active-pid", func(t *testing.T, _, _ string, _ *server) string {
			source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "stopped"})
			if err := os.WriteFile(filepath.Join(source, "pid"), []byte(strings.TrimSpace(pidString(os.Getpid()))), 0o600); err != nil {
				t.Fatal(err)
			}
			return source
		}, codes.FailedPrecondition},
		{"existing", func(t *testing.T, root, source string, _ *server) string {
			writeDestinationDescriptor(t, root, "mach-docker")
			return source
		}, codes.AlreadyExists},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := canonicalTempDir(t)
			source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "stopped"})
			s := &server{root: root, guestAgent: []byte("agent")}
			source = test.set(t, root, source, s)
			_, err := s.ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source})
			if status.Code(err) != test.code {
				t.Fatalf("error = %v, want %s", err, test.code)
			}
		})
	}
}

func TestImportDockerMapsCancellationAndCleansStaging(t *testing.T) {
	root := canonicalTempDir(t)
	source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "stopped"})
	stubDockerImportSeed(t, context.Canceled)
	s := &server{root: root, guestAgent: []byte("agent")}
	if _, err := s.ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source}); status.Code(err) != codes.Canceled {
		t.Fatalf("error = %v, want canceled", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "machines"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("canceled import left entries: %v", entries)
	}
}

func TestImportDockerCleansFailedStagingAndRejectsExternalMachinesDir(t *testing.T) {
	root := canonicalTempDir(t)
	source := writeDockerImportSource(t, "mach-docker", legacy.RecordedState{Name: "stopped"})
	sentinel := errors.New("seed failed")
	stubDockerImportSeed(t, sentinel)
	s := &server{root: root, guestAgent: []byte("agent")}
	if _, err := s.ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source}); status.Code(err) != codes.Internal || !strings.Contains(err.Error(), sentinel.Error()) {
		t.Fatalf("error = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "machines"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed import left entries: %v", entries)
	}

	external := canonicalTempDir(t)
	config := []byte("machines_dir: " + external + "\n")
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("external machines dir error = %v", err)
	}
	if entries, _ := os.ReadDir(external); len(entries) != 0 {
		t.Fatalf("external machines directory changed: %v", entries)
	}
}

func stubDockerImportSeed(t *testing.T, result error) {
	t.Helper()
	previous := createDockerImportSeed
	createDockerImportSeed = func(_ context.Context, directory, id, _ string, _ []byte, _ []HostShare, _ string) error {
		if result != nil {
			return result
		}
		if err := os.WriteFile(filepath.Join(directory, "cidata.iso"), make([]byte, 512), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600)
	}
	t.Cleanup(func() { createDockerImportSeed = previous })
}

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func writeDockerImportSource(t *testing.T, name string, state legacy.RecordedState) string {
	t.Helper()
	return writeDockerImportSourceAt(t, filepath.Join(canonicalTempDir(t), name), name, state)
}

func writeDockerImportSourceAt(t *testing.T, directory, name string, state legacy.RecordedState) string {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	descriptor := legacy.Machine{ID: "source-id", Config: legacy.MachineConfig{
		Name: name, System: true, CPUs: 2, MemoryMiB: 2048, DiskGiB: 1,
	}, State: state, PID: uint32(1<<31 - 1), IPAddress: netip.MustParseAddr("192.0.2.10")}
	data, err := yaml.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "machine.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "disk.raw"), make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "efi_vars.bin"), []byte("legacy EFI state"), 0o600); err != nil {
		t.Fatal(err)
	}
	return directory
}

func writeDestinationDescriptor(t *testing.T, root, name string) {
	t.Helper()
	directory := filepath.Join(root, "machines", name)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	machine := legacy.Machine{ID: "existing", Config: legacy.MachineConfig{Name: name, System: true}, State: legacy.RecordedState{Name: "stopped"}}
	data, _ := yaml.Marshal(machine)
	if err := os.WriteFile(filepath.Join(directory, "machine.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func pidString(pid int) string { return strconv.Itoa(pid) }
