package control

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/legacy"
)

func dockerMachine(t *testing.T, root, name, id string) legacy.Machine {
	t.Helper()
	directory := filepath.Join(root, "machines", name+"-"+id)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "disk.raw"), make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600); err != nil {
		t.Fatal(err)
	}
	marker, err := json.Marshal(dockerImportProvenance{
		Schema: 1, SourceCanonicalPath: root + "-source-" + name,
		SourceDescriptorName:   "machine.yaml",
		SourceDescriptorSHA256: strings.Repeat("b", 64), SourceDiskSHA256: strings.Repeat("a", 64),
		DestinationID: id, DestinationDiskSHA256: strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, dockerImportProvenanceFile), marker, 0o600); err != nil {
		t.Fatal(err)
	}
	return legacy.Machine{ID: id, Directory: directory, Config: legacy.MachineConfig{Name: name, System: true}}
}

func TestSelectLegacyDockerMachinePrefersSystem(t *testing.T) {
	root := t.TempDir()
	docker := dockerMachine(t, root, "mach-docker", "docker-id")
	system := dockerMachine(t, root, "mach-system", "system-id")
	got, err := selectLegacyDockerMachine(root, []legacy.Machine{docker, system})
	if err != nil || got.ID != system.ID {
		t.Fatalf("selected %#v, %v", got, err)
	}
}

func TestSelectLegacyDockerMachineRejectsAmbiguity(t *testing.T) {
	root := t.TempDir()
	first := dockerMachine(t, root, "mach-system", "one")
	second := dockerMachine(t, root, "MACH-SYSTEM", "two")
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{first, second}); err == nil {
		t.Fatal("duplicate protected name was accepted")
	}
	second = dockerMachine(t, root, "mach-docker", "one")
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{first, second}); err == nil {
		t.Fatal("duplicate protected ID was accepted")
	}
	ordinary := dockerMachine(t, root, "ordinary", "one")
	ordinary.Config.Name = "ordinary"
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{first, ordinary}); err == nil {
		t.Fatal("selected ID duplicated by an ordinary descriptor was accepted")
	}
}

func TestSelectLegacyDockerMachineRequiresMatchingImportProvenance(t *testing.T) {
	root := t.TempDir()
	machine := dockerMachine(t, root, "mach-system", "system-id")
	marker := filepath.Join(machine.Directory, dockerImportProvenanceFile)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{machine}); err == nil {
		t.Fatal("missing import provenance was accepted")
	}
	for _, value := range []dockerImportProvenance{
		{Schema: 1, SourceCanonicalPath: "/source", SourceDescriptorSHA256: strings.Repeat("b", 64), SourceDiskSHA256: strings.Repeat("a", 64), DestinationID: "other", DestinationDiskSHA256: strings.Repeat("a", 64)},
		{Schema: 1, SourceCanonicalPath: "relative", SourceDescriptorSHA256: strings.Repeat("b", 64), SourceDiskSHA256: strings.Repeat("a", 64), DestinationID: machine.ID, DestinationDiskSHA256: strings.Repeat("a", 64)},
		{Schema: 1, SourceCanonicalPath: filepath.Join(root, "source"), SourceDescriptorSHA256: strings.Repeat("b", 64), SourceDiskSHA256: strings.Repeat("a", 64), DestinationID: machine.ID, DestinationDiskSHA256: strings.Repeat("a", 64)},
		{Schema: 1, SourceCanonicalPath: "/source", SourceDescriptorSHA256: strings.Repeat("b", 64), SourceDiskSHA256: strings.Repeat("a", 64), DestinationID: machine.ID, DestinationDiskSHA256: strings.Repeat("c", 64)},
	} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := selectLegacyDockerMachine(root, []legacy.Machine{machine}); err == nil {
			t.Fatalf("mismatched import provenance was accepted: %#v", value)
		}
	}
}

func TestSelectLegacyDockerMachineRejectsUnsafeDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	machine := legacy.Machine{ID: "id", Directory: outside, Config: legacy.MachineConfig{Name: "mach-system", System: true}}
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{machine}); err == nil {
		t.Fatal("outside directory was accepted")
	}
	real := dockerMachine(t, root, "real", "real")
	link := filepath.Join(root, "machines", "mach-system-link")
	if err := os.Symlink(real.Directory, link); err != nil {
		t.Fatal(err)
	}
	machine.Directory = link
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{machine}); err == nil {
		t.Fatal("symlinked directory was accepted")
	}
	ancestorTarget := filepath.Join(root, "real-parent")
	if err := os.MkdirAll(filepath.Join(ancestorTarget, "machine"), 0o700); err != nil {
		t.Fatal(err)
	}
	ancestorLink := filepath.Join(root, "linked-parent")
	if err := os.Symlink(ancestorTarget, ancestorLink); err != nil {
		t.Fatal(err)
	}
	machine.Directory = filepath.Join(ancestorLink, "machine")
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{machine}); err == nil {
		t.Fatal("directory below a symlinked ancestor was accepted")
	}
}

func TestSelectLegacyDockerMachineNotConfigured(t *testing.T) {
	_, err := selectLegacyDockerMachine(t.TempDir(), nil)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected error: %v", err)
	}
}
