package control

import (
	"context"
	"net"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type workerHealthFixture struct {
	guest.UnimplementedGuestServiceServer
	calls    atomic.Int32
	failures int32
	machine  string
	address  string
}

func (f *workerHealthFixture) Health(context.Context, *guest.HealthRequest) (*guest.HealthResponse, error) {
	if f.calls.Add(1) <= f.failures {
		return nil, status.Error(codes.Unavailable, "guest agent is still booting")
	}
	return &guest.HealthResponse{MachineId: f.machine, IpAddresses: []string{f.address}}, nil
}

func workerHealthClient(t *testing.T, fixture *workerHealthFixture) guest.GuestServiceClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	guest.RegisterGuestServiceServer(rpc, fixture)
	go rpc.Serve(listener)
	t.Cleanup(func() {
		rpc.Stop()
		listener.Close()
	})
	connection, err := grpc.NewClient("passthrough:///worker-health-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close() })
	return guest.NewGuestServiceClient(connection)
}

func TestWorkerRegistryStopsOwnedProcess(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	worker := &managedWorker{process: cmd.Process, done: make(chan struct{})}
	registry := &workerRegistry{byID: map[string]*managedWorker{"fixture": worker}}
	go func() {
		cmd.Wait()
		close(worker.done)
	}()
	if got := registry.state("fixture"); got != "starting" {
		t.Fatalf("initial state %q", got)
	}
	done := make(chan struct{})
	go func() {
		registry.close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker shutdown timed out")
	}
	if !registry.closing || registry.state("fixture") != "stopping" {
		t.Fatal("shutdown did not mark the worker as stopping")
	}
}

func TestWaitWorkerReady(t *testing.T) {
	worker := &managedWorker{done: make(chan struct{}), readyDone: make(chan struct{})}
	close(worker.readyDone)
	if err := waitWorkerReady(t.Context(), worker); err != nil {
		t.Fatal(err)
	}

	exited := &managedWorker{done: make(chan struct{}), readyDone: make(chan struct{})}
	close(exited.done)
	if err := waitWorkerReady(t.Context(), exited); status.Code(err) != codes.Unavailable {
		t.Fatalf("exited worker error: %v", err)
	}

	waiting := &managedWorker{done: make(chan struct{}), readyDone: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitWorkerReady(ctx, waiting); status.Code(err) != codes.Canceled {
		t.Fatalf("canceled wait error: %v", err)
	}
}

func TestAgentStartupTimeoutRetryClaimedOnceAndNotAfterStop(t *testing.T) {
	s := &server{}
	worker := &managedWorker{}
	if !s.claimWorkerRetry(worker, t.Context()) {
		t.Fatal("first retry was not claimed")
	}
	if s.claimWorkerRetry(worker, t.Context()) {
		t.Fatal("retry was claimed more than once")
	}
	stopped := &managedWorker{stopping: true}
	if s.claimWorkerRetry(stopped, t.Context()) {
		t.Fatal("stopped worker was retried")
	}
}

func TestWaitForWorkerRetriesTransientHealthUntilReady(t *testing.T) {
	const id = "00112233-4455-4677-8899-aabbccddeeff"
	fixture := &workerHealthFixture{failures: 2, machine: id, address: "192.0.2.10"}
	worker := &managedWorker{
		done:      make(chan struct{}),
		readyDone: make(chan struct{}),
		directory: t.TempDir(),
		logPath:   "/tmp/worker.log",
	}
	s := &server{workers: workerRegistry{byID: map[string]*managedWorker{id: worker}}}
	machine := &api.Machine{Id: id, Name: "fixture"}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := s.waitForWorker(ctx, workerHealthClient(t, fixture), worker, machine); err != nil {
		t.Fatal(err)
	}
	if got := fixture.calls.Load(); got != 3 {
		t.Fatalf("health calls = %d, want 3", got)
	}
	if !worker.ready || s.workers.state(id) != "running" || worker.ipAddress != fixture.address {
		t.Fatalf("worker readiness = ready:%t state:%q address:%q", worker.ready, s.workers.state(id), worker.ipAddress)
	}
}

func TestWaitForWorkerRejectsUnexpectedIdentityWithoutRetry(t *testing.T) {
	const id = "00112233-4455-4677-8899-aabbccddeeff"
	fixture := &workerHealthFixture{machine: "unexpected", address: "192.0.2.10"}
	worker := &managedWorker{
		done:      make(chan struct{}),
		readyDone: make(chan struct{}),
		logPath:   "/tmp/worker.log",
	}
	s := &server{workers: workerRegistry{byID: map[string]*managedWorker{id: worker}}}
	machine := &api.Machine{Id: id, Name: "fixture"}

	if err := s.waitForWorker(t.Context(), workerHealthClient(t, fixture), worker, machine); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("identity gate error = %v", err)
	}
	if got := fixture.calls.Load(); got != 1 {
		t.Fatalf("health calls = %d, want 1", got)
	}
	if worker.ready || s.workers.state(id) != "starting" {
		t.Fatalf("worker passed identity gate: ready:%t state:%q", worker.ready, s.workers.state(id))
	}
}

func TestStartWorkerModeKeepsProtectedExceptionInternal(t *testing.T) {
	s := &server{}
	protected := &api.Machine{Name: "mach-system", System: true}
	if _, err := s.startWorker(t.Context(), protected); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("public worker start accepted protected machine: %v", err)
	}
	if _, err := s.startProtectedLegacyWorker(t.Context(), protected); status.Code(err) != codes.Unavailable {
		t.Fatalf("internal protected path did not reach host capability check: %v", err)
	}
	regular := &api.Machine{Name: "user-vm"}
	if _, err := s.startProtectedLegacyWorker(t.Context(), regular); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("internal protected path accepted regular machine: %v", err)
	}
}
