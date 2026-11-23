package control

import (
	"os"
	"path/filepath"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestInspectOptionalVMNetReservation(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "source.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, nativeWorkers: true, fixtureWorkers: true}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "network-fixture", Image: image}); err != nil {
		t.Fatal(err)
	}
	request := &api.GetMachineRequest{IncludeNetwork: true}
	before, err := s.GetMachine(t.Context(), request)
	if err != nil || before.GetMachine().GetVmnet() != nil {
		t.Fatalf("inspect without reservation: %v, %v", before, err)
	}
	directory := filepath.Join(root, "machines", "network-fixture")
	for name, contents := range map[string]string{
		managedDiskMarker:  before.GetMachine().GetId(),
		managedNetworkFile: "192.168.75.0/24\n192.168.75.28\n",
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	after, err := s.GetMachine(t.Context(), request)
	network := after.GetMachine().GetVmnet()
	if err != nil || network.GetSubnet() != "192.168.75.0/24" || network.GetGuestIp() != "192.168.75.28" ||
		network.GetMacAddress() == "" || network.GetShared() || after.GetMachine().GetIpAddress() != "" {
		t.Fatalf("inspect reservation: %v, %v", after, err)
	}
	if err := os.WriteFile(filepath.Join(directory, managedNetworkFile), []byte("192.168.75.0/24\n192.168.75.28\nshared\n18080:8080/tcp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shared, err := s.GetMachine(t.Context(), request)
	if err != nil || !shared.GetMachine().GetVmnet().GetShared() || shared.GetMachine().GetVmnet().GetMacAddress() != network.GetMacAddress() ||
		len(shared.GetMachine().GetVmnet().GetForwards()) != 1 || shared.GetMachine().GetVmnet().GetForwards()[0] != "18080:8080/tcp" {
		t.Fatalf("inspect shared reservation: %v, %v", shared, err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "offline-fixture", Image: image}); err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListMachines(t.Context(), &api.ListMachinesRequest{VmnetOnly: true})
	if err != nil || len(listed.GetMachines()) != 1 || listed.GetMachines()[0].GetName() != "network-fixture" ||
		!listed.GetMachines()[0].GetVmnet().GetShared() {
		t.Fatalf("list network status: %v, %v", listed, err)
	}
	if err := os.WriteFile(filepath.Join(directory, managedNetworkFile), []byte("malformed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMachine(t.Context(), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("inspect malformed reservation: %v", err)
	}
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{}); err != nil {
		t.Fatalf("lifecycle lookup must work with malformed network config: %v", err)
	}
}
