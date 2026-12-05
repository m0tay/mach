package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
)

// TestMain doubles as a fake VM worker: startWorkerMode re-executes
// os.Executable(), which under `go test` is this test binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "worker-agent-") {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestStartWorkerReleasesRegistryLock(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "source.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, nativeWorkers: true, fixtureWorkers: true}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "lock-fixture", Image: image}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "lock-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	machine := got.GetMachine()
	directory := filepath.Join(root, "machines", "lock-fixture")
	if err := os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(machine.GetId()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	worker, err := s.startWorker(t.Context(), machine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = worker.process.Kill()
		select {
		case <-worker.done:
		case <-time.After(5 * time.Second): // a leaked lock also blocks the exit path
		}
	})
	done := make(chan string, 1)
	go func() {
		state, _ := s.workers.snapshot(machine.GetId())
		done <- state
	}()
	select {
	case state := <-done:
		if state == "" {
			t.Fatal("started worker is not registered")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("registry lock still held after a successful worker start")
	}
}
