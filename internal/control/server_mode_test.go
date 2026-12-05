package control

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func TestSnapshotReportsRuntimeAddress(t *testing.T) {
	s := &server{}
	s.workers.byID = map[string]*managedWorker{
		"fixture": {ready: true, ipAddress: "192.168.64.8"},
	}
	machine := s.snapshot(legacy.Config{}, legacy.Machine{ID: "fixture", Config: legacy.MachineConfig{Name: "debian"}})
	if machine.GetState() != "running" || machine.GetIpAddress() != "192.168.64.8" {
		t.Fatalf("runtime snapshot = %+v", machine)
	}
}

func TestSystemDiagnosticsSurfaceInvalidLegacyPaths(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("machines_dir: "+external+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	if _, err := s.Status(context.Background(), &api.StatusRequest{}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "outside state root") {
		t.Fatalf("status error = %v", err)
	}
	if _, err := s.Doctor(context.Background(), &api.DoctorRequest{}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "outside state root") {
		t.Fatalf("doctor error = %v", err)
	}
}
