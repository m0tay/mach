package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A create's slow phase (image, seed, disk copy) must not block reads or
// unrelated metadata changes, and must keep its name reserved.
func TestCreateUnlockedPhase(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("test-agent")}
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { createDiskCopy = cloneOrCopy })
	createDiskCopy = func(source, target string) error {
		close(entered)
		<-release
		return cloneOrCopy(source, target)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.CreateMachine(context.Background(), &api.CreateMachineRequest{Name: "slow", Image: image})
		done <- err
	}()
	<-entered

	listed := make(chan *api.ListMachinesResponse, 1)
	go func() {
		response, _ := s.ListMachines(context.Background(), &api.ListMachinesRequest{})
		listed <- response
	}()
	select {
	case response := <-listed:
		if len(response.GetMachines()) != 0 {
			t.Fatalf("half-made machine listed: %v", response.GetMachines())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ListMachines blocked behind a create's disk copy")
	}
	_, err := s.CreateMachine(context.Background(), &api.CreateMachineRequest{Name: "slow", Image: image})
	if status.Code(err) != codes.AlreadyExists {
		t.Fatalf("second create of a pending name = %v, want AlreadyExists", err)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	response, err := s.ListMachines(context.Background(), &api.ListMachinesRequest{})
	if err != nil || len(response.GetMachines()) != 1 || response.GetMachines()[0].GetName() != "slow" {
		t.Fatalf("after create: %v, %v", response.GetMachines(), err)
	}
	if len(s.pendingCreates) != 0 {
		t.Fatalf("reservation not released: %v", s.pendingCreates)
	}
}

func TestCreateFailureReleasesName(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("test-agent")}
	t.Cleanup(func() { createDiskCopy = cloneOrCopy })
	createDiskCopy = func(string, string) error { return errors.New("disk full") }
	if _, err := s.CreateMachine(context.Background(), &api.CreateMachineRequest{Name: "retry", Image: image}); err == nil {
		t.Fatal("create succeeded with a failing disk copy")
	}
	if _, err := os.Stat(filepath.Join(root, "machines", "retry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("half-made directory left behind: %v", err)
	}
	createDiskCopy = cloneOrCopy
	if _, err := s.CreateMachine(context.Background(), &api.CreateMachineRequest{Name: "retry", Image: image}); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
}
