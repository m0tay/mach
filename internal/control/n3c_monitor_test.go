package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/applecontainer"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/networkhelper"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func n3cMonitorClient(t *testing.T) *networkhelper.Client {
	t.Helper()
	socket := n3bStartHelper(t, []networkhelper.Network{n3bNetwork("mon", "n3c")}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := networkhelper.Dial(ctx, socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func n3cFastMonitor(t *testing.T) {
	t.Helper()
	old := networkMonitorInterval
	networkMonitorInterval = 10 * time.Millisecond
	t.Cleanup(func() { networkMonitorInterval = old })
}

func TestN3cMonitorNetworkMarksDegradedOnce(t *testing.T) {
	n3cFastMonitor(t)
	client := n3cMonitorClient(t)
	machine := &api.Machine{Id: "n3c-id", Name: "n3c"}
	worker := &managedWorker{done: make(chan struct{}), networkClient: client}
	s := &server{}
	s.workers.byID = map[string]*managedWorker{machine.GetId(): worker}

	finished := make(chan struct{})
	go func() {
		s.monitorNetwork(worker, machine)
		close(finished)
	}()
	// A healthy helper keeps the monitor running.
	time.Sleep(50 * time.Millisecond)
	if s.workers.networkDegraded(machine.GetId()) {
		t.Fatal("healthy helper marked degraded")
	}
	_ = client.Close()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("monitor did not stop after helper failure")
	}
	if !s.workers.networkDegraded(machine.GetId()) {
		t.Fatal("failed helper not marked degraded")
	}
	events, err := s.events.snapshot(0)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.GetKind() == "network.degraded" && event.GetResource() == "n3c" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("network.degraded events = %d, want 1", count)
	}
}

func TestN3cMonitorNetworkIgnoresReplacedWorker(t *testing.T) {
	n3cFastMonitor(t)
	client := n3cMonitorClient(t)
	_ = client.Close()
	machine := &api.Machine{Id: "n3c-old", Name: "n3c-old"}
	stale := &managedWorker{done: make(chan struct{}), networkClient: client}
	current := &managedWorker{done: make(chan struct{})}
	s := &server{}
	s.workers.byID = map[string]*managedWorker{machine.GetId(): current}
	s.monitorNetwork(stale, machine)
	if stale.networkDegraded || current.networkDegraded {
		t.Fatal("replaced worker's failure changed degraded state")
	}
}

func TestN3cMonitorNetworkStopsWithWorker(t *testing.T) {
	old := networkMonitorInterval
	networkMonitorInterval = time.Hour
	t.Cleanup(func() { networkMonitorInterval = old })
	worker := &managedWorker{done: make(chan struct{})}
	close(worker.done)
	finished := make(chan struct{})
	go func() {
		(&server{}).monitorNetwork(worker, &api.Machine{Id: "x"})
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("monitor did not stop when the worker finished")
	}
}

func TestN3cListEngines(t *testing.T) {
	old := appleContainerInspect
	t.Cleanup(func() { appleContainerInspect = old })
	s := &server{root: t.TempDir()}

	appleContainerInspect = func(context.Context, bool) (applecontainer.Snapshot, error) {
		return applecontainer.Snapshot{Version: "1.0", State: "running", Compatible: true}, nil
	}
	response, err := s.ListEngines(t.Context(), &api.ListEnginesRequest{})
	if err != nil || len(response.GetEngines()) != 1 || response.GetEngines()[0].GetName() != "container" {
		t.Fatalf("ListEngines = %v, %v", response, err)
	}

	// An unavailable Apple container runtime is omitted, not an error.
	appleContainerInspect = func(context.Context, bool) (applecontainer.Snapshot, error) {
		return applecontainer.Snapshot{}, applecontainer.ErrUnavailable
	}
	response, err = s.ListEngines(t.Context(), &api.ListEnginesRequest{})
	if err != nil || len(response.GetEngines()) != 0 {
		t.Fatalf("unavailable ListEngines = %v, %v", response, err)
	}

	appleContainerInspect = func(context.Context, bool) (applecontainer.Snapshot, error) {
		return applecontainer.Snapshot{}, errors.New("broken")
	}
	if _, err := s.ListEngines(t.Context(), &api.ListEnginesRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("broken ListEngines code = %v", status.Code(err))
	}
}
