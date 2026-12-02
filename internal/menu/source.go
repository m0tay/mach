// Package menu implements the controller-backed Mach menu worker.
package menu

import (
	"context"
	"errors"
	"fmt"
	"sort"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Snapshot is the read-only controller state displayed by the menu worker.
type Snapshot struct {
	ControllerState string
	Machines        []Machine
	Engines         []Engine
}

type Machine struct {
	Name      string
	State     string
	IsDefault bool
	IsSystem  bool
}

type Engine struct {
	Name  string
	State string
}

type systemClient interface {
	Status(context.Context, *api.StatusRequest, ...grpc.CallOption) (*api.StatusResponse, error)
}

type machineClient interface {
	ListMachines(context.Context, *api.ListMachinesRequest, ...grpc.CallOption) (*api.ListMachinesResponse, error)
	GetMachine(context.Context, *api.GetMachineRequest, ...grpc.CallOption) (*api.GetMachineResponse, error)
	StartMachine(context.Context, *api.StartMachineRequest, ...grpc.CallOption) (*api.StartMachineResponse, error)
	StopMachine(context.Context, *api.StopMachineRequest, ...grpc.CallOption) (*api.StopMachineResponse, error)
}

// ChangeMachine asks the controller to perform a VM lifecycle action. The menu
// never mutates metadata or starts host processes itself.
func (s Source) ChangeMachine(ctx context.Context, name, action string) error {
	if _, ok := ctx.Deadline(); !ok {
		return fmt.Errorf("menu controller action requires a deadline")
	}
	result, err := s.machines.GetMachine(ctx, &api.GetMachineRequest{Name: name})
	if err != nil {
		return fmt.Errorf("resolve menu machine: %w", err)
	}
	machine := result.GetMachine()
	if machine.GetId() == "" {
		return errors.New("controller returned a machine without an ID")
	}
	if machine.GetSystem() {
		return errors.New("protected infrastructure requires its engine lifecycle")
	}
	switch action {
	case "start":
		_, err = s.machines.StartMachine(ctx, &api.StartMachineRequest{Name: machine.GetId()})
	case "stop":
		_, err = s.machines.StopMachine(ctx, &api.StopMachineRequest{Name: machine.GetId()})
	case "restart":
		_, err = s.machines.StopMachine(ctx, &api.StopMachineRequest{Name: machine.GetId()})
		if status.Code(err) == codes.NotFound {
			err = nil
		}
		if err == nil {
			_, err = s.machines.StartMachine(ctx, &api.StartMachineRequest{Name: machine.GetId()})
		}
	default:
		return fmt.Errorf("unknown menu machine action %q", action)
	}
	if err != nil {
		return fmt.Errorf("%s menu machine: %w", action, err)
	}
	return nil
}

type engineClient interface {
	ListEngines(context.Context, *api.ListEnginesRequest, ...grpc.CallOption) (*api.ListEnginesResponse, error)
}

// Source reads and changes menu state exclusively through controller RPCs.
type Source struct {
	system   systemClient
	machines machineClient
	engines  engineClient
}

func NewSource(connection grpc.ClientConnInterface) Source {
	return Source{
		system:   api.NewSystemServiceClient(connection),
		machines: api.NewMachineServiceClient(connection),
		engines:  api.NewEngineServiceClient(connection),
	}
}

func newSource(system systemClient, machines machineClient, engines engineClient) Source {
	return Source{system: system, machines: machines, engines: engines}
}

// Snapshot queries controller-owned state. The caller must provide a deadline.
func (s Source) Snapshot(ctx context.Context) (Snapshot, error) {
	if _, ok := ctx.Deadline(); !ok {
		return Snapshot{}, fmt.Errorf("menu controller query requires a deadline")
	}
	status, err := s.system.Status(ctx, &api.StatusRequest{})
	if err != nil {
		return Snapshot{}, fmt.Errorf("query controller status: %w", err)
	}
	listed, err := s.machines.ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true})
	if err != nil {
		return Snapshot{}, fmt.Errorf("query controller machines: %w", err)
	}
	engineList, err := s.engines.ListEngines(ctx, &api.ListEnginesRequest{})
	if err != nil {
		return Snapshot{}, fmt.Errorf("query controller engines: %w", err)
	}

	result := Snapshot{ControllerState: status.GetState()}
	for _, machine := range listed.GetMachines() {
		result.Machines = append(result.Machines, Machine{
			Name: machine.GetName(), State: machine.GetState(), IsDefault: machine.GetDefaultMachine(), IsSystem: machine.GetSystem(),
		})
	}
	for _, engine := range engineList.GetEngines() {
		result.Engines = append(result.Engines, Engine{Name: engine.GetName(), State: engine.GetState()})
	}
	sort.Slice(result.Machines, func(i, j int) bool { return result.Machines[i].Name < result.Machines[j].Name })
	sort.Slice(result.Engines, func(i, j int) bool { return result.Engines[i].Name < result.Engines[j].Name })
	return result, nil
}
