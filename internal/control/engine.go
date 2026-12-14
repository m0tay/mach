package control

import (
	"context"
	"errors"
	"os"

	"github.com/m0tay/mach/internal/applecontainer"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var appleContainerInspect = applecontainer.Inspect
var appleContainerSetRunning = applecontainer.SetRunning

func (s *server) ListEngines(ctx context.Context, _ *api.ListEnginesRequest) (*api.ListEnginesResponse, error) {
	response, err := s.GetEngine(ctx, &api.GetEngineRequest{Name: "container"})
	if err != nil && status.Code(err) != codes.Unavailable {
		return nil, err
	}
	result := &api.ListEnginesResponse{}
	if response != nil {
		result.Engines = append(result.Engines, response.Engine)
	}
	for _, name := range []string{"docker", "k3s"} {
		engine, err := s.legacyEngine(ctx, name)
		if err != nil {
			return nil, err
		}
		if engine.State != "not configured" {
			result.Engines = append(result.Engines, engine)
		}
	}
	return result, nil
}

func (s *server) GetEngine(ctx context.Context, req *api.GetEngineRequest) (*api.GetEngineResponse, error) {
	switch req.GetName() {
	case "linux-builder":
		return s.getLinuxBuilder(), nil
	case "docker", "k3s":
		engine, err := s.legacyEngine(ctx, req.GetName())
		if err != nil {
			return nil, err
		}
		return &api.GetEngineResponse{Engine: engine}, nil
	case "container":
	default:
		return nil, status.Error(codes.NotFound, "engine not found")
	}
	s.engineMu.RLock()
	defer s.engineMu.RUnlock()
	snapshot, err := appleContainerInspect(ctx, req.GetIncludeClusters())
	if err != nil {
		return nil, engineError(ctx, err)
	}
	engine := &api.Engine{
		Name: "container", Kind: "apple", Primary: true, Version: snapshot.Version,
		State: snapshot.State, Compatible: snapshot.Compatible, Diagnostic: snapshot.Diagnostic,
	}
	for _, cluster := range snapshot.Clusters {
		engine.Clusters = append(engine.Clusters, &api.Cluster{Id: cluster.ID, State: cluster.Status.State})
	}
	return &api.GetEngineResponse{Engine: engine}, nil
}

func (s *server) SetEngineState(ctx context.Context, req *api.SetEngineStateRequest) (*api.SetEngineStateResponse, error) {
	if req.GetName() == "linux-builder" {
		return s.setLinuxBuilder(ctx, req.GetDesiredState())
	}
	if req.GetName() == "docker" {
		return s.setDockerState(ctx, req.GetDesiredState())
	}
	if req.GetName() != "container" {
		return nil, status.Error(codes.NotFound, "engine not found")
	}
	if req.GetDesiredState() != "running" && req.GetDesiredState() != "stopped" {
		return nil, status.Error(codes.InvalidArgument, "engine state must be running or stopped")
	}
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	snapshot, err := appleContainerSetRunning(ctx, req.GetDesiredState() == "running")
	if err != nil {
		return nil, engineError(ctx, err)
	}
	if !snapshot.Compatible {
		return nil, status.Errorf(codes.Unavailable, "Apple container: %s %s", snapshot.State, snapshot.Diagnostic)
	}
	if snapshot.State != req.GetDesiredState() {
		return nil, status.Errorf(codes.Unavailable, "Apple container reports %s", snapshot.State)
	}
	s.events.publish("engine.state_confirmed", "container", snapshot.State, timestamppb.Now())
	return &api.SetEngineStateResponse{Operation: &api.Operation{Resource: "container", State: snapshot.State}}, nil
}

func (s *server) setDockerState(ctx context.Context, desired string) (*api.SetEngineStateResponse, error) {
	switch desired {
	case "enabled", "disabled", "running", "stopped", "restarted":
	default:
		return nil, status.Error(codes.InvalidArgument, "Docker state must be enabled, disabled, running, stopped, or restarted")
	}
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	descriptor, selectErr := selectLegacyDockerMachine(s.root, state.Machines)
	policy, present, policyErr := readDockerPolicy(s.root)
	if policyErr != nil {
		return nil, status.Error(codes.FailedPrecondition, policyErr.Error())
	}
	if errors.Is(selectErr, os.ErrNotExist) {
		if (desired == "enabled" || desired == "running") && s.managedVMCreation() {
			if err := s.provisionEngine(ctx); err != nil {
				return nil, err
			}
			state, err = s.load()
			if err != nil {
				return nil, err
			}
			descriptor, selectErr = selectLegacyDockerMachine(s.root, state.Machines)
		}
	}
	if errors.Is(selectErr, os.ErrNotExist) {
		if desired == "disabled" && !present {
			return dockerOperation("disabled"), nil
		}
		return nil, status.Error(codes.NotFound, "legacy Docker compatibility infrastructure is not configured")
	}
	if selectErr != nil {
		return nil, status.Error(codes.FailedPrecondition, selectErr.Error())
	}
	if present && (policy.MachineID != descriptor.ID || policy.Name != descriptor.Config.Name) {
		return nil, status.Error(codes.Aborted, "Docker compatibility infrastructure changed after opt-in")
	}
	if desired == "enabled" || desired == "running" || desired == "restarted" {
		if err := validateLegacyDockerDisk(descriptor); err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	machine := s.snapshot(state.Config, descriptor)
	backend := s.activeDockerBackend()
	switch desired {
	case "enabled":
		policy = dockerPolicy{Enabled: true, MachineID: descriptor.ID, Name: descriptor.Config.Name}
		if err := writeDockerPolicy(s.root, policy); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
		if err := backend.Start(ctx, machine); err != nil {
			return nil, err
		}
		desired = "running"
	case "disabled":
		if present && policy.Enabled {
			if err := backend.Stop(ctx, machine); err != nil {
				return nil, err
			}
		}
		policy = dockerPolicy{Enabled: false, MachineID: descriptor.ID, Name: descriptor.Config.Name}
		if err := writeDockerPolicy(s.root, policy); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	case "running", "stopped", "restarted":
		if !present || !policy.Enabled {
			return nil, status.Error(codes.Aborted, "Docker compatibility is disabled; run machctl docker enable")
		}
		var err error
		switch desired {
		case "running":
			err = backend.Start(ctx, machine)
		case "stopped":
			err = backend.Stop(ctx, machine)
		case "restarted":
			err = backend.Restart(ctx, machine)
			desired = "running"
		}
		if err != nil {
			return nil, err
		}
	}
	s.events.publish("engine.state_confirmed", "docker", desired, timestamppb.Now())
	return dockerOperation(desired), nil
}

func dockerOperation(state string) *api.SetEngineStateResponse {
	return &api.SetEngineStateResponse{Operation: &api.Operation{Resource: "docker", State: state}}
}

func engineError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	if errors.Is(err, applecontainer.ErrUnavailable) {
		return status.Error(codes.Unavailable, err.Error())
	}
	return status.Error(codes.FailedPrecondition, err.Error())
}
