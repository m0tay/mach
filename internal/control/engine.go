package control

import (
	"context"
	"errors"

	"github.com/m0tay/mach/internal/applecontainer"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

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
	snapshot, err := applecontainer.Inspect(ctx, req.GetIncludeClusters())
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
	if req.GetName() != "container" {
		return nil, status.Error(codes.NotFound, "engine not found")
	}
	if req.GetDesiredState() != "running" && req.GetDesiredState() != "stopped" {
		return nil, status.Error(codes.InvalidArgument, "engine state must be running or stopped")
	}
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	snapshot, err := applecontainer.SetRunning(ctx, req.GetDesiredState() == "running")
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

func engineError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	if errors.Is(err, applecontainer.ErrUnavailable) {
		return status.Error(codes.Unavailable, err.Error())
	}
	return status.Error(codes.FailedPrecondition, err.Error())
}
