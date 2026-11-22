package control

import (
	"context"
	"math"
	"strconv"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *server) GetConfig(_ context.Context, req *api.GetConfigRequest) (*api.GetConfigResponse, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	cpus, memory, disk := machineResources(&api.CreateMachineRequest{}, state.Config)
	entries := []*api.ConfigEntry{
		{Key: "default_cpus", Value: strconv.FormatUint(uint64(cpus), 10)},
		{Key: "default_memory_mib", Value: strconv.FormatUint(memory, 10)},
		{Key: "default_disk_gib", Value: strconv.FormatUint(disk, 10)},
	}
	if key := req.GetKey(); key != "" {
		for _, entry := range entries {
			if entry.GetKey() == key {
				return &api.GetConfigResponse{Entries: []*api.ConfigEntry{entry}}, nil
			}
		}
		return nil, status.Errorf(codes.NotFound, "configuration key %q not found", key)
	}
	return &api.GetConfigResponse{Entries: entries}, nil
}

func (s *server) SetConfig(ctx context.Context, req *api.SetConfigRequest) (*api.SetConfigResponse, error) {
	key := req.GetKey()
	var maximum uint64
	switch key {
	case "default_cpus":
		maximum = math.MaxUint32
	case "default_memory_mib":
		maximum = math.MaxUint64 >> 20
	case "default_disk_gib":
		maximum = math.MaxInt64 >> 30
	default:
		return nil, status.Errorf(codes.NotFound, "configuration key %q not found", key)
	}
	value, err := strconv.ParseUint(req.GetValue(), 10, 64)
	if err != nil || value == 0 || value > maximum {
		return nil, status.Errorf(codes.InvalidArgument, "%s must be an integer from 1 through %d", key, maximum)
	}
	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err := checkQuiescent(state); err != nil {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	if err := patchConfig(s.root, key, value); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return &api.SetConfigResponse{Entry: &api.ConfigEntry{Key: key, Value: strconv.FormatUint(value, 10)}}, nil
}
