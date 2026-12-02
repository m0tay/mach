package menu

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeSystem struct{ err error }

func (f fakeSystem) Status(context.Context, *api.StatusRequest, ...grpc.CallOption) (*api.StatusResponse, error) {
	return &api.StatusResponse{State: "ready"}, f.err
}

type fakeMachines struct {
	request *api.ListMachinesRequest
	err     error
	machine *api.Machine
	calls   []string
	stopErr error
}

func (f *fakeMachines) ListMachines(_ context.Context, request *api.ListMachinesRequest, _ ...grpc.CallOption) (*api.ListMachinesResponse, error) {
	f.request = request
	return &api.ListMachinesResponse{Machines: []*api.Machine{
		{Name: "zeta", State: "stopped", System: true},
		{Name: "alpha", State: "running", DefaultMachine: true},
	}}, f.err
}

func (f *fakeMachines) GetMachine(_ context.Context, request *api.GetMachineRequest, _ ...grpc.CallOption) (*api.GetMachineResponse, error) {
	f.calls = append(f.calls, "get:"+request.GetName())
	machine := f.machine
	if machine == nil {
		machine = &api.Machine{Id: "machine-id", Name: request.GetName()}
	}
	return &api.GetMachineResponse{Machine: machine}, f.err
}

func (f *fakeMachines) StartMachine(_ context.Context, request *api.StartMachineRequest, _ ...grpc.CallOption) (*api.StartMachineResponse, error) {
	f.calls = append(f.calls, "start:"+request.GetName())
	return &api.StartMachineResponse{}, nil
}

func (f *fakeMachines) StopMachine(_ context.Context, request *api.StopMachineRequest, _ ...grpc.CallOption) (*api.StopMachineResponse, error) {
	f.calls = append(f.calls, "stop:"+request.GetName())
	return &api.StopMachineResponse{}, f.stopErr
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

func TestChangeMachineUsesControllerAndResolvedID(t *testing.T) {
	for _, test := range []struct {
		action  string
		stopErr error
		want    string
	}{
		{"start", nil, "get:dev start:machine-id"},
		{"stop", nil, "get:dev stop:machine-id"},
		{"restart", nil, "get:dev stop:machine-id start:machine-id"},
		{"restart", status.Error(codes.NotFound, "already stopped"), "get:dev stop:machine-id start:machine-id"},
	} {
		machines := &fakeMachines{stopErr: test.stopErr}
		source := newSource(fakeSystem{}, machines, fakeEngines{})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := source.ChangeMachine(ctx, "dev", test.action)
		cancel()
		if err != nil || strings.Join(machines.calls, " ") != test.want {
			t.Errorf("%s calls %v, error %v", test.action, machines.calls, err)
		}
	}
}

func TestChangeMachineRejectsUnsafeActions(t *testing.T) {
	for _, test := range []struct {
		name    string
		machine *api.Machine
		action  string
	}{
		{"system", &api.Machine{Id: "system-id", System: true}, "stop"},
		{"missing ID", &api.Machine{Name: "dev"}, "start"},
		{"unknown action", &api.Machine{Id: "machine-id"}, "delete"},
	} {
		t.Run(test.name, func(t *testing.T) {
			machines := &fakeMachines{machine: test.machine}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := newSource(fakeSystem{}, machines, fakeEngines{}).ChangeMachine(ctx, "dev", test.action); err == nil {
				t.Fatal("unsafe action succeeded")
			}
			if len(machines.calls) != 1 {
				t.Fatalf("mutation RPC called: %v", machines.calls)
			}
		})
	}
	if err := newSource(fakeSystem{}, &fakeMachines{}, fakeEngines{}).ChangeMachine(context.Background(), "dev", "start"); err == nil {
		t.Fatal("action without deadline succeeded")
	}
}
