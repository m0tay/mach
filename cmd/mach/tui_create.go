package main

import (
	"context"
	"io"
	"strconv"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	_ tui.CreateDefaultsProvider = dashboardBackend{}
	_ tui.ProgressCreator        = dashboardBackend{}
)

// CreateDefaults reads the controller's configured values for a new VM. Keys
// the controller does not know (default_distro on an older one) stay empty.
func (b dashboardBackend) CreateDefaults(ctx context.Context) (tui.CreateDefaults, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewSystemServiceClient(b.conn).GetConfig(ctx, &api.GetConfigRequest{})
	if err != nil {
		return tui.CreateDefaults{}, err
	}
	var defaults tui.CreateDefaults
	for _, entry := range response.GetEntries() {
		value := entry.GetValue()
		switch entry.GetKey() {
		case "default_distro":
			defaults.Distro = value
		case "default_cpus":
			n, _ := strconv.ParseUint(value, 10, 32)
			defaults.CPUs = uint32(n)
		case "default_memory_mib":
			defaults.MemoryMiB, _ = strconv.ParseUint(value, 10, 64)
		case "default_disk_gib":
			defaults.DiskGiB, _ = strconv.ParseUint(value, 10, 64)
		}
	}
	return defaults, nil
}

// CreateMachineWithProgress creates a VM and reports each phase to progress.
// It falls back to the plain call on a controller without the streaming RPC.
func (b dashboardBackend) CreateMachineWithProgress(ctx context.Context, request tui.CreateMachineRequest, progress func(tui.CreateProgress)) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, adminCommandTimeout("vm create"))
	defer cancel()
	client := api.NewMachineServiceClient(b.conn)
	apiRequest := &api.CreateMachineRequest{
		Name: request.Name, Distro: request.Distro, Image: request.Image, Cpus: request.CPUs,
		MemoryMib: request.MemoryMiB, DiskGib: request.DiskGiB, Network: request.Network,
		Isolated: request.Isolated, ShareUsers: request.ShareUsers,
	}
	stream, err := client.CreateMachineWithProgress(ctx, &api.CreateMachineWithProgressRequest{Request: apiRequest})
	seen := false
	for err == nil {
		var message *api.CreateMachineWithProgressResponse
		if message, err = stream.Recv(); err != nil {
			break
		}
		seen = true
		if result := message.GetResult(); result != nil {
			return dashboardOperation(result.GetOperation()), nil
		}
		if p := message.GetProgress(); p != nil {
			if label := createProgressLabel(p.GetPhase()); label != "" {
				progress(tui.CreateProgress{Phase: label, BytesDone: p.GetBytesDownloaded(), BytesPerSecond: p.GetBytesPerSecond()})
			}
		}
	}
	if !seen && status.Code(err) == codes.Unimplemented {
		response, err := client.CreateMachine(ctx, apiRequest)
		return dashboardOperation(response.GetOperation()), err
	}
	if err == io.EOF {
		return tui.Operation{}, status.Error(codes.Internal, "create progress stream ended without a result")
	}
	return tui.Operation{}, err
}
