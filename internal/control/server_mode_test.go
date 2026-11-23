package control

import (
	"testing"

	"github.com/m0tay/mach/internal/legacy"
)

func TestManagedVMCreationFollowsNativeWorkerMode(t *testing.T) {
	if (&server{}).managedVMCreation() {
		t.Fatal("disabled controller advertised managed VM creation")
	}
	if !(&server{nativeWorkers: true}).managedVMCreation() {
		t.Fatal("native controller did not advertise managed VM creation")
	}
}

func TestSnapshotReportsInactiveMachineStopped(t *testing.T) {
	s := &server{}
	machine := s.snapshot(legacy.Config{}, legacy.Machine{ID: "fixture", Config: legacy.MachineConfig{Name: "debian"}})
	if machine.GetState() != "stopped" {
		t.Fatalf("inactive state = %q", machine.GetState())
	}
}
