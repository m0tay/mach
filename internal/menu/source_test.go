package menu

import (
	"context"
	"errors"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
)

type fakeSystem struct{ err error }

func (f fakeSystem) Status(context.Context, *api.StatusRequest, ...grpc.CallOption) (*api.StatusResponse, error) {
	return &api.StatusResponse{State: "ready"}, f.err
}

type fakeMachines struct {
	request *api.ListMachinesRequest
	err     error
}

func (f *fakeMachines) ListMachines(_ context.Context, request *api.ListMachinesRequest, _ ...grpc.CallOption) (*api.ListMachinesResponse, error) {
	f.request = request
	return &api.ListMachinesResponse{Machines: []*api.Machine{
		{Name: "zeta", State: "stopped", System: true},
		{Name: "alpha", State: "running", DefaultMachine: true},
	}}, f.err
}

type fakeEngines struct{ err error }

func (f fakeEngines) ListEngines(context.Context, *api.ListEnginesRequest, ...grpc.CallOption) (*api.ListEnginesResponse, error) {
	return &api.ListEnginesResponse{Engines: []*api.Engine{
		{Name: "docker", State: "not configured"}, {Name: "container", State: "running"},
	}}, f.err
}

func TestSnapshotReadsControllerState(t *testing.T) {
	machines := &fakeMachines{}
	source := newSource(fakeSystem{}, machines, fakeEngines{})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, err := source.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !machines.request.GetIncludeSystem() {
		t.Fatal("menu omitted controller-owned system machines")
	}
	if got.ControllerState != "ready" || len(got.Machines) != 2 || got.Machines[0].Name != "alpha" || !got.Machines[0].IsDefault {
		t.Fatalf("unexpected machine snapshot: %#v", got)
	}
	if len(got.Engines) != 2 || got.Engines[0].Name != "container" {
		t.Fatalf("unexpected engine snapshot: %#v", got.Engines)
	}
}

func TestSnapshotRequiresDeadline(t *testing.T) {
	_, err := newSource(fakeSystem{}, &fakeMachines{}, fakeEngines{}).Snapshot(context.Background())
	if err == nil || err.Error() != "menu controller query requires a deadline" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSnapshotReportsRPCBoundary(t *testing.T) {
	want := errors.New("offline")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := newSource(fakeSystem{err: want}, &fakeMachines{}, fakeEngines{}).Snapshot(ctx)
	if !errors.Is(err, want) {
		t.Fatalf("error does not preserve controller failure: %v", err)
	}
}
