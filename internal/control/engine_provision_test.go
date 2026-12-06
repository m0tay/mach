package control

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/legacy"
)

func TestEngineProvisionMarker(t *testing.T) {
	machine := dockerMachine(t, t.TempDir(), "mach-system", "system-id")
	if err := writeEngineProvision(machine.Directory, engineProvision{Schema: 1, MachineID: machine.ID, DockerVersion: engineDockerVersion, K3sVersion: engineK3sVersion, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := verifyEngineProvision(machine); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(machine.Directory, engineProvisionMarkerFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("marker permissions: %v, %v", info, err)
	}
}

func TestVerifyEngineProvisionRejectsInvalidMarker(t *testing.T) {
	machine := dockerMachine(t, t.TempDir(), "mach-system", "system-id")
	marker := filepath.Join(machine.Directory, engineProvisionMarkerFile)
	write := func(data string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(marker, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(marker, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"Schema":1,"MachineID":"other"}`, 0o600)
	if err := verifyEngineProvision(machine); err == nil {
		t.Fatal("wrong machine ID was accepted")
	}
	write(`{"Schema":1,"MachineID":"system-id"}`, 0o640)
	if err := verifyEngineProvision(machine); err == nil {
		t.Fatal("group-readable marker was accepted")
	}
	write(`{"Schema":1,"MachineID":"system-id","extra":true}`, 0o600)
	if err := verifyEngineProvision(machine); err == nil {
		t.Fatal("unknown marker field was accepted")
	}
	write(`{"Schema":1,"MachineID":"system-id"} {}`, 0o600)
	if err := verifyEngineProvision(machine); err == nil {
		t.Fatal("trailing marker data was accepted")
	}
	write(`{"Schema":1,"MachineID":"system-id"}`, 0o600)
	if err := os.Remove(filepath.Join(machine.Directory, managedDiskMarker)); err != nil {
		t.Fatal(err)
	}
	if err := verifyEngineProvision(machine); err == nil {
		t.Fatal("missing managed-disk marker was accepted")
	}
}

func TestSelectLegacyDockerMachineAcceptsEngineProvision(t *testing.T) {
	root := t.TempDir()
	machine := dockerMachine(t, root, "mach-system", "system-id")
	if err := os.Remove(filepath.Join(machine.Directory, dockerImportProvenanceFile)); err != nil {
		t.Fatal(err)
	}
	if err := writeEngineProvision(machine.Directory, engineProvision{Schema: 1, MachineID: machine.ID}); err != nil {
		t.Fatal(err)
	}
	if got, err := selectLegacyDockerMachine(root, []legacy.Machine{machine}); err != nil || got.ID != machine.ID {
		t.Fatalf("selected %#v, %v", got, err)
	}
	if err := os.Remove(filepath.Join(machine.Directory, engineProvisionMarkerFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := selectLegacyDockerMachine(root, []legacy.Machine{machine}); err == nil {
		t.Fatal("machine without either provenance marker was accepted")
	}
}

func TestEngineProvisionScript(t *testing.T) {
	script := engineProvisionScript()
	for _, value := range []string{engineDockerVersion, engineK3sVersion, engineDockerSHA256} {
		if !strings.Contains(script, value) {
			t.Fatalf("script does not contain %q", value)
		}
	}
	path := filepath.Join(t.TempDir(), "provision.sh")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/bin/sh", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v: %s", err, output)
	}
}
