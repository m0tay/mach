package control

import (
	"context"
	"os/exec"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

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
