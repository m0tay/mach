package control

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func p5Hermetic(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MACH_HOME", filepath.Join(home, "mach"))
	t.Setenv("DOCKER_CONFIG", filepath.Join(home, "docker"))
	t.Setenv("KUBECONFIG", filepath.Join(home, "kube"))
}

func p5Machine(t *testing.T, s *server, name string) *api.Machine {
	t.Helper()
	image := filepath.Join(s.root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: name, Image: image}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return got.GetMachine()
}

func TestP5StopMachineForce(t *testing.T) {
	p5Hermetic(t)
	s := &server{root: t.TempDir(), nativeWorkers: true, fixtureWorkers: true}
	machine := p5Machine(t, s, "p5-lifecycle")
	directory := filepath.Join(s.root, "machines", machine.GetName())
	if err := os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(machine.GetId()), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartMachine(t.Context(), &api.StartMachineRequest{Name: machine.GetName()}); err != nil {
		t.Fatal(err)
	}
	response, err := s.StopMachine(t.Context(), &api.StopMachineRequest{Name: machine.GetName(), Force: true})
	if err != nil || response.GetOperation().GetState() != "stopped" {
		t.Fatalf("stop response = %+v, error = %v", response, err)
	}
	if got := s.workers.state(machine.GetId()); got != "unknown" {
		t.Fatalf("stopped state = %q", got)
	}
}

func TestP5StartWorkerModeGuards(t *testing.T) {
	p5Hermetic(t)
	machine := &api.Machine{Id: "p5-id", Name: "p5-name"}
	for _, test := range []struct {
		name string
		make func() *server
		ctx  func(context.Context) context.Context
		code codes.Code
	}{
		{"not-native", func() *server { return &server{} }, func(ctx context.Context) context.Context { return ctx }, codes.Unavailable},
		{"expired", func() *server { return &server{nativeWorkers: true} }, func(context.Context) context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		}, codes.Unavailable},
		{"closing", func() *server { return &server{nativeWorkers: true, workers: workerRegistry{closing: true}} }, func(ctx context.Context) context.Context { return ctx }, codes.Unavailable},
		{"stop-requested", func() *server {
			return &server{nativeWorkers: true, workers: workerRegistry{stopRequested: map[string]bool{"p5-id": true}}}
		}, func(ctx context.Context) context.Context { return ctx }, codes.Aborted},
		{"protected-public", func() *server { return &server{nativeWorkers: true} }, func(ctx context.Context) context.Context { return ctx }, codes.FailedPrecondition},
		{"protected-internal", func() *server { return &server{nativeWorkers: true} }, func(ctx context.Context) context.Context { return ctx }, codes.FailedPrecondition},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := test.make()
			candidate := machine
			protected := test.name == "protected-public" || test.name == "protected-internal"
			if protected {
				candidate = &api.Machine{Id: "p5-system", Name: "mach-system", System: test.name == "protected-public"}
			}
			var err error
			if test.name == "protected-internal" {
				_, err = s.startProtectedLegacyWorker(test.ctx(context.Background()), &api.Machine{Id: "p5-user", Name: "user"})
			} else {
				_, err = s.startWorkerMode(test.ctx(context.Background()), candidate, false)
			}
			if status.Code(err) != test.code {
				t.Fatalf("code = %v, error = %v", status.Code(err), err)
			}
		})
	}
}

func TestP5RegistryRetryAndStopBranches(t *testing.T) {
	p5Hermetic(t)
	s := &server{workers: workerRegistry{stopRequested: map[string]bool{"p5": true}}}
	w := &managedWorker{machineID: "p5"}
	if s.claimWorkerRetry(nil, t.Context()) || s.claimWorkerRetry(w, t.Context()) {
		t.Fatal("nil or canceled stop-requested worker was claimed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.claimWorkerRetry(&managedWorker{}, ctx) {
		t.Fatal("canceled worker was claimed")
	}
	s.clearStopRequest("p5")
	if !s.claimWorkerRetry(w, t.Context()) || s.claimWorkerRetry(w, t.Context()) {
		t.Fatal("retry claim policy failed")
	}
	if err := (&managedWorker{process: &os.Process{Pid: -1}}).stop(false); err == nil {
		t.Fatal("invalid process stop unexpectedly succeeded")
	}
}

func TestP5WorkerReadyFailuresAndManagedDiskErrors(t *testing.T) {
	p5Hermetic(t)
	s := &server{}
	file := filepath.Join(t.TempDir(), "not-directory")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	released := 0
	w := &managedWorker{directory: file, bootRelease: func() { released++ }}
	s.workers.byID = map[string]*managedWorker{"p5": w}
	if status.Code(s.workerReady("p5", "p5", w, "192.0.2.5")) != codes.FailedPrecondition {
		t.Fatal("directory error was not returned")
	}
	if !w.stopping || released != 1 {
		t.Fatalf("failed worker state = stopping:%v released:%d", w.stopping, released)
	}

	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, legacyAgentMarker), 0o700); err != nil {
		t.Fatal(err)
	}
	w = &managedWorker{directory: directory, bootRelease: func() { released++ }}
	s.workers.byID = map[string]*managedWorker{"p5": w}
	if status.Code(s.workerReady("p5", "p5", w, "192.0.2.5")) != codes.FailedPrecondition {
		t.Fatal("marker write error was not returned")
	}
	if !w.stopping {
		t.Fatal("marker failure did not stop worker")
	}

	if _, err := isManagedDisk(file, "p5"); err == nil {
		t.Fatal("managed disk accepted a non-directory")
	}
	if err := s.workerReady("missing", "p5", w, ""); err != nil {
		t.Fatalf("stale worker returned error: %v", err)
	}
}

func TestP5StartWorkerMetadataErrors(t *testing.T) {
	p5Hermetic(t)
	root := t.TempDir()
	s := &server{root: root, nativeWorkers: true}
	if _, err := s.startWorker(t.Context(), &api.Machine{Id: "missing", Name: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing metadata error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("bad: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.startWorker(t.Context(), &api.Machine{Id: "missing", Name: "missing"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("invalid metadata error = %v", err)
	}

	s = &server{root: filepath.Join(root, "file-root"), nativeWorkers: true}
	if err := os.WriteFile(s.root, []byte("root"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.startWorker(t.Context(), &api.Machine{Id: "missing", Name: "missing"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unreadable root error = %v", err)
	}
}

// wedgedWorkerEnv makes the TestMain fake worker ignore SIGTERM.
const wedgedWorkerEnv = "MACH_TEST_WEDGED_WORKER"

// A stop sent while the guest is still booting must finish even when the
// worker never acts on SIGTERM: the controller escalates to a hard kill.
func TestStopDuringBootEscalatesWedgedWorker(t *testing.T) {
	p5Hermetic(t)
	t.Setenv(wedgedWorkerEnv, "1")
	previous := workerStopGrace
	workerStopGrace = 300 * time.Millisecond
	t.Cleanup(func() { workerStopGrace = previous })
	s := &server{root: t.TempDir(), nativeWorkers: true, fixtureWorkers: true}
	machine := p5Machine(t, s, "p5-wedged")
	directory := filepath.Join(s.root, "machines", machine.GetName())
	if err := os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(machine.GetId()), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartMachine(t.Context(), &api.StartMachineRequest{Name: machine.GetName()}); err != nil {
		t.Fatal(err)
	}
	if got := s.workers.state(machine.GetId()); got != "starting" {
		t.Fatalf("state before stop = %q, want starting", got)
	}
	// Let the fake worker install its SIGTERM disposition first.
	time.Sleep(200 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started := time.Now()
	response, err := s.StopMachine(ctx, &api.StopMachineRequest{Name: machine.GetName()})
	if err != nil || response.GetOperation().GetState() != "stopped" {
		t.Fatalf("stop response = %+v, error = %v", response, err)
	}
	if elapsed := time.Since(started); elapsed < workerStopGrace {
		t.Fatalf("worker stopped after %v, before the graceful window; it should have ignored SIGTERM", elapsed)
	}
	if got := s.workers.state(machine.GetId()); got != "unknown" {
		t.Fatalf("stopped state = %q", got)
	}
}
