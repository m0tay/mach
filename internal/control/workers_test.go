package control

import (
	"os/exec"
	"testing"
	"time"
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
