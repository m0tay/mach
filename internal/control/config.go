package control

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/m0tay/mach/internal/distro"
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
		{Key: "boot_concurrency", Value: strconv.FormatUint(uint64(state.Config.BootConcurrency), 10)},
		{Key: "default_cpus", Value: strconv.FormatUint(uint64(cpus), 10)},
		{Key: "default_memory_mib", Value: strconv.FormatUint(memory, 10)},
		{Key: "default_disk_gib", Value: strconv.FormatUint(disk, 10)},
		{Key: "default_distro", Value: cmp.Or(state.Config.DefaultDistro, distro.Default)},
		{Key: "share_users", Value: strconv.FormatBool(state.Config.ShareUsers)},
		{Key: "rosetta", Value: strconv.FormatBool(state.Config.Rosetta)},
		{Key: "dns.enabled", Value: strconv.FormatBool(state.Config.DNSEnabled)},
		{Key: "restore_vms", Value: strconv.FormatBool(state.Config.RestoreVMs)},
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
	value, err := parseConfigSetting(key, req.GetValue())
	if err != nil {
		return nil, err
	}
	if key == "dns.enabled" {
		if err := s.setDNSPolicy(ctx, value.(bool)); err != nil {
			return nil, err
		}
		return &api.SetConfigResponse{Entry: &api.ConfigEntry{Key: key, Value: fmt.Sprint(value)}}, nil
	}
	unlock := s.lockMetadata(ctx, "set config")
	defer unlock()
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
	if key == "boot_concurrency" {
		s.bootGateFor(state.Config).setLimit(int(value.(uint64)))
	}
	return &api.SetConfigResponse{Entry: &api.ConfigEntry{Key: key, Value: fmt.Sprint(value)}}, nil
}

func parseConfigSetting(key, input string) (any, error) {
	var maximum uint64
	switch key {
	case "default_distro":
		if _, ok := distro.Lookup(input); !ok {
			names := make([]string, 0, 4)
			for _, d := range distro.All() {
				names = append(names, d.Name)
			}
			return nil, status.Errorf(codes.InvalidArgument, "default_distro must be one of: %s", strings.Join(names, ", "))
		}
		return input, nil
	case "rosetta", "dns.enabled", "restore_vms", "share_users":
		if input != "true" && input != "false" {
			return nil, status.Errorf(codes.InvalidArgument, "%s must be true or false", key)
		}
		return input == "true", nil
	case "default_cpus":
		maximum = math.MaxUint32
	case "default_memory_mib":
		maximum = math.MaxUint64 >> 20
	case "default_disk_gib":
		maximum = math.MaxInt64 >> 30
	case "boot_concurrency":
		maximum = maxBootConcurrency
	default:
		return nil, status.Errorf(codes.NotFound, "configuration key %q not found", key)
	}
	value, err := strconv.ParseUint(input, 10, 64)
	if err != nil || value == 0 || value > maximum {
		return nil, status.Errorf(codes.InvalidArgument, "%s must be an integer from 1 through %d", key, maximum)
	}
	return value, nil
}
