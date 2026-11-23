package control

import "testing"

func TestManagedVMCreationFollowsNativeWorkerMode(t *testing.T) {
	if (&server{}).managedVMCreation() {
		t.Fatal("disabled controller advertised managed VM creation")
	}
	if !(&server{nativeWorkers: true}).managedVMCreation() {
		t.Fatal("native controller did not advertise managed VM creation")
	}
}
