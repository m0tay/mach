package control

import (
	"context"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/applecontainer"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
)

// TestMain doubles as a fake VM worker: startWorkerMode re-executes
// os.Executable(), which under `go test` is this test binary.
func TestMain(m *testing.M) {
	if current, err := user.Current(); err == nil && os.Getenv("HOME") == current.HomeDir {
		panic("host side effect in test: real HOME")
	}
	// The root mach-networkd is a real host service; no unit test may reach it.
	if err := os.Setenv("MACH_NETWORK_SOCKET", filepath.Join(os.TempDir(), "mach-no-network-helper.sock")); err != nil {
		panic(err)
	}
	// Tests that exercise launchd install a fake; anything else reaching
	// launchctl would act on the user's real controller.
	launchctlCommand = func(context.Context, ...string) error { panic("host side effect in test: launchctl") }
	// The Apple container engine is the user's real system service.
	appleContainerInspect = func(context.Context, bool) (applecontainer.Snapshot, error) {
		panic("host side effect in test: container engine inspect")
	}
	appleContainerSetRunning = func(context.Context, bool) (applecontainer.Snapshot, error) {
		panic("host side effect in test: container engine start/stop")
	}
	// Image downloads may only reach a local test server.
	realDownload := downloadImageBytes
	downloadImageBytes = func(ctx context.Context, url string, destination io.Writer, maxSize int64) error {
		if !strings.HasPrefix(url, "http://127.0.0.1:") {
			panic("host side effect in test: download " + url)
		}
		return realDownload(ctx, url, destination, maxSize)
	}
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "worker-agent-") {
		if os.Getenv(wedgedWorkerEnv) == "1" {
			// Model a worker wedged mid-boot that never acts on SIGTERM.
			signal.Ignore(syscall.SIGTERM)
		}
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
	done := make(chan struct{})
	go func() {
		s.workers.snapshot(machine.GetId())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("registry lock still held after a successful worker start")
	}
}
