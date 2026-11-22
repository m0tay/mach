package control

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestControllerOwnsMachineMetadataLifecycle(t *testing.T) {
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
		t.Fatalf("delete machine with active Rust PID: %v", err)
	}
	if err := os.Remove(pidPath); err != nil {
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
