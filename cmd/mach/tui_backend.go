package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/machdns"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// dashboardBackend translates the controller API and explicit host file
// operations into the controller-neutral dashboard contract.
type dashboardBackend struct{ conn *grpc.ClientConn }

var _ tui.DashboardBackend = dashboardBackend{}

func dashboardRPC(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, timeout)
}

func (b dashboardBackend) ListMachines(ctx context.Context, request tui.MachineListRequest) ([]tui.Machine, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: request.IncludeSystem})
	if err != nil {
		return nil, err
	}
	machines := make([]tui.Machine, 0, len(response.GetMachines()))
	for _, machine := range response.GetMachines() {
		machines = append(machines, dashboardMachine(machine))
	}
	return machines, nil
}

func (b dashboardBackend) GetMachine(ctx context.Context, name string) (tui.Machine, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).GetMachine(ctx, &api.GetMachineRequest{Name: name, IncludeNetwork: true})
	if err != nil {
		return tui.Machine{}, err
	}
	return dashboardMachine(response.GetMachine()), nil
}

// DefaultMachineProblem returns why the configured default VM cannot be
// resolved, or "" when it resolves or no default is configured.
func (b dashboardBackend) DefaultMachineProblem(ctx context.Context) string {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	_, err := api.NewMachineServiceClient(b.conn).GetMachine(ctx, &api.GetMachineRequest{})
	if message := status.Convert(err).Message(); err != nil && message != control.NoDefaultMachineMessage {
		return message
	}
	return ""
}

func (b dashboardBackend) CreateMachine(ctx context.Context, request tui.CreateMachineRequest) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, adminCommandTimeout("vm create"))
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).CreateMachine(ctx, &api.CreateMachineRequest{
		Name: request.Name, Distro: request.Distro, Image: request.Image, Cpus: request.CPUs,
		MemoryMib: request.MemoryMiB, DiskGib: request.DiskGiB, Network: request.Network,
		Isolated: request.Isolated, ShareUsers: request.ShareUsers,
	})
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) CloneMachine(ctx context.Context, request tui.CloneMachineRequest) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, adminCommandTimeout("vm clone"))
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).CloneMachine(ctx, &api.CloneMachineRequest{Source: request.Source, Name: request.Name})
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) RenameMachine(ctx context.Context, request tui.RenameMachineRequest) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).RenameMachine(ctx, &api.RenameMachineRequest{Name: request.Name, NewName: request.NewName})
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) StartMachine(ctx context.Context, name string) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, adminCommandTimeout("vm start"))
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).StartMachine(ctx, &api.StartMachineRequest{Name: name})
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) StopMachine(ctx context.Context, request tui.StopMachineRequest) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, adminCommandTimeout("vm stop"))
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).StopMachine(ctx, &api.StopMachineRequest{Name: request.Name, Force: request.Force})
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) RestartMachine(ctx context.Context, name string) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, adminCommandTimeout("vm restart"))
	defer cancel()
	response, err := restartMachine(ctx, api.NewMachineServiceClient(b.conn), name)
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) DeleteMachine(ctx context.Context, request tui.DeleteMachineRequest) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).DeleteMachine(ctx, &api.DeleteMachineRequest{Name: request.Name, Force: request.Force})
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) SetDefaultMachine(ctx context.Context, name string) (tui.Machine, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).SetDefaultMachine(ctx, &api.SetDefaultMachineRequest{Name: name})
	if err != nil {
		return tui.Machine{}, err
	}
	return dashboardMachine(response.GetMachine()), nil
}

func (b dashboardBackend) MachineLogs(ctx context.Context, request tui.MachineLogRequest) (tui.TextStream, error) {
	console, previous := false, false
	switch request.Source {
	case tui.MachineLogWorker:
	case tui.MachineLogConsole:
		console = true
	case tui.MachineLogPreviousConsole:
		console, previous = true, true
	default:
		return nil, fmt.Errorf("unknown machine log source %q", request.Source)
	}
	streamCtx, cancel := context.WithCancel(ctx)
	stream, err := api.NewMachineServiceClient(b.conn).StreamMachineLogs(streamCtx, &api.StreamMachineLogsRequest{
		Name: request.Machine, Console: console, Previous: previous, Follow: request.Follow,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	return dashboardMachineLogStream{stream: stream, cancel: cancel}, nil
}

func (b dashboardBackend) ShellCommand(name string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	cmd := exec.Command(self, "-m", name)
	cmd.Args[0] = "mach"
	return cmd
}

func (b dashboardBackend) ListNetworks(ctx context.Context) (tui.NetworkList, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).ListNetworks(ctx, &api.ListNetworksRequest{})
	if err != nil {
		return tui.NetworkList{}, err
	}
	result := tui.NetworkList{Helper: dashboardHelper(response.GetHelper()), Networks: make([]tui.Network, 0, len(response.GetNetworks()))}
	for _, network := range response.GetNetworks() {
		result.Networks = append(result.Networks, dashboardNetwork(network))
	}
	return result, nil
}

func (b dashboardBackend) GetNetwork(ctx context.Context, name string) (tui.Network, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewMachineServiceClient(b.conn).GetNetwork(ctx, &api.GetNetworkRequest{Name: name})
	if err != nil {
		return tui.Network{}, err
	}
	return dashboardNetwork(response.GetNetwork()), nil
}

func (b dashboardBackend) ListEngines(ctx context.Context) ([]tui.Engine, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewEngineServiceClient(b.conn).ListEngines(ctx, &api.ListEnginesRequest{})
	if err != nil {
		return nil, err
	}
	engines := make([]tui.Engine, 0, len(response.GetEngines()))
	for _, engine := range response.GetEngines() {
		engines = append(engines, dashboardEngine(engine))
	}
	return engines, nil
}

func (b dashboardBackend) GetEngine(ctx context.Context, name string) (tui.Engine, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewEngineServiceClient(b.conn).GetEngine(ctx, &api.GetEngineRequest{Name: name, IncludeClusters: true})
	if err != nil {
		return tui.Engine{}, err
	}
	return dashboardEngine(response.GetEngine()), nil
}

func (b dashboardBackend) SetEngineState(ctx context.Context, name, desiredState string) (tui.Operation, error) {
	ctx, cancel := dashboardRPC(ctx, adminCommandTimeout("docker "+desiredState))
	defer cancel()
	response, err := api.NewEngineServiceClient(b.conn).SetEngineState(ctx, &api.SetEngineStateRequest{Name: name, DesiredState: desiredState})
	return dashboardOperation(response.GetOperation()), err
}

func (b dashboardBackend) EngineLogs(ctx context.Context, name string, lines uint32) (string, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewEngineServiceClient(b.conn).EngineLogs(ctx, &api.EngineLogsRequest{Name: name, Lines: lines})
	if err != nil {
		return "", err
	}
	return response.GetText(), nil
}

func (b dashboardBackend) DNSStatus(ctx context.Context) (tui.DNSStatus, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewSystemServiceClient(b.conn).GetConfig(ctx, &api.GetConfigRequest{Key: "dns.enabled"})
	if err != nil {
		return tui.DNSStatus{}, err
	}
	if len(response.GetEntries()) != 1 {
		return tui.DNSStatus{}, errors.New("controller returned an incomplete DNS configuration")
	}
	enabled, err := strconv.ParseBool(response.GetEntries()[0].GetValue())
	if err != nil {
		return tui.DNSStatus{}, errors.New("controller returned an invalid DNS configuration")
	}
	result := tui.DNSStatus{Enabled: enabled, Address: control.DNSAddress(), Resolver: "unknown"}
	if resolver, resolverErr := machdns.ReadResolver(resolverPath, result.Address); resolverErr == nil {
		result.Resolver = string(resolver)
	}
	if enabled {
		result.Reachable = machdns.Probe(ctx, result.Address) == nil
	}
	return result, nil
}

func (b dashboardBackend) SetDNSEnabled(ctx context.Context, enabled bool) (tui.DNSStatus, error) {
	requestCtx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	_, err := api.NewSystemServiceClient(b.conn).SetConfig(requestCtx, &api.SetConfigRequest{Key: "dns.enabled", Value: strconv.FormatBool(enabled)})
	cancel()
	if err != nil {
		return tui.DNSStatus{}, err
	}
	return b.DNSStatus(ctx)
}

func (b dashboardBackend) SystemStatus(ctx context.Context) (tui.SystemStatus, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewSystemServiceClient(b.conn).Status(ctx, &api.StatusRequest{})
	if err != nil {
		return tui.SystemStatus{}, err
	}
	result := tui.SystemStatus{Version: response.GetVersion(), State: response.GetState(), SocketPath: response.GetSocketPath(), ManagedVMCreation: response.GetManagedVmCreation()}
	if started := response.GetStartedAt(); started != nil {
		result.StartedAt = started.AsTime()
	}
	return result, nil
}

func (b dashboardBackend) Doctor(ctx context.Context) (tui.DoctorReport, error) {
	ctx, cancel := dashboardRPC(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewSystemServiceClient(b.conn).Doctor(ctx, &api.DoctorRequest{})
	if err != nil {
		return tui.DoctorReport{}, err
	}
	return tui.DoctorReport{
		MinimumCPUs: response.GetMinimumCpus(), MaximumCPUs: response.GetMaximumCpus(),
		MinimumMemoryBytes: response.GetMinimumMemoryBytes(), MaximumMemoryBytes: response.GetMaximumMemoryBytes(),
		Checks: []tui.DoctorCheck{
			{Name: "controller", State: "ok", Detail: "native worker probe passed"},
			{Name: "cpus", State: "ok", Detail: fmt.Sprintf("per VM %d-%d", response.GetMinimumCpus(), response.GetMaximumCpus())},
			{Name: "memory", State: "ok", Detail: fmt.Sprintf("per VM %d-%d bytes", response.GetMinimumMemoryBytes(), response.GetMaximumMemoryBytes())},
		},
	}, nil
}

func (b dashboardBackend) WatchEvents(ctx context.Context, afterSequence uint64) (tui.EventStream, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	stream, err := api.NewSystemServiceClient(b.conn).WatchEvents(streamCtx, &api.WatchEventsRequest{AfterSequence: afterSequence})
	if err != nil {
		cancel()
		return nil, err
	}
	return dashboardEventStream{stream: stream, cancel: cancel}, nil
}

func (b dashboardBackend) Upload(ctx context.Context, request tui.TransferRequest) (tui.Operation, error) {
	if err := dashboardTransferRequest(request); err != nil {
		return tui.Operation{}, err
	}
	input, err := os.Open(request.LocalPath)
	if err != nil {
		return tui.Operation{}, err
	}
	defer input.Close()
	if err := transferGuestFile(ctx, api.NewMachineServiceClient(b.conn), &api.TransferStart{Machine: request.Machine, Path: request.GuestPath, Upload: true}, input, io.Discard); err != nil {
		return tui.Operation{}, err
	}
	return tui.Operation{Resource: request.Machine, State: "complete"}, nil
}

func (b dashboardBackend) Download(ctx context.Context, request tui.TransferRequest) (tui.Operation, error) {
	if err := dashboardTransferRequest(request); err != nil {
		return tui.Operation{}, err
	}
	if _, err := os.Lstat(request.LocalPath); err == nil && !request.Overwrite {
		return tui.Operation{}, fmt.Errorf("%s already exists", request.LocalPath)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return tui.Operation{}, err
	}
	directory, base := filepath.Dir(request.LocalPath), filepath.Base(request.LocalPath)
	temporary, err := os.CreateTemp(directory, "."+base+".mach-*")
	if err != nil {
		return tui.Operation{}, err
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := transferGuestFile(ctx, api.NewMachineServiceClient(b.conn), &api.TransferStart{Machine: request.Machine, Path: request.GuestPath}, strings.NewReader(""), temporary); err != nil {
		_ = temporary.Close()
		return tui.Operation{}, err
	}
	if err := temporary.Close(); err != nil {
		return tui.Operation{}, err
	}
	if request.Overwrite {
		err = os.Rename(temporaryPath, request.LocalPath)
	} else {
		err = os.Link(temporaryPath, request.LocalPath)
		if err == nil {
			err = os.Remove(temporaryPath)
		}
	}
	if err != nil {
		return tui.Operation{}, err
	}
	return tui.Operation{Resource: request.Machine, State: "complete"}, nil
}

func dashboardTransferRequest(request tui.TransferRequest) error {
	if request.Machine == "" || request.LocalPath == "" || !filepath.IsAbs(request.GuestPath) {
		return errors.New("machine, local path, and absolute guest path are required")
	}
	return nil
}

type dashboardMachineLogStream struct {
	stream grpc.ServerStreamingClient[api.StreamMachineLogsResponse]
	cancel context.CancelFunc
}

func (s dashboardMachineLogStream) Recv() (string, error) {
	response, err := s.stream.Recv()
	if err != nil {
		return "", err
	}
	return string(response.GetData()), nil
}
func (s dashboardMachineLogStream) Close() error { s.cancel(); return nil }

type dashboardEventStream struct {
	stream grpc.ServerStreamingClient[api.WatchEventsResponse]
	cancel context.CancelFunc
}

func (s dashboardEventStream) Recv() (tui.Event, error) {
	response, err := s.stream.Recv()
	if err != nil {
		return tui.Event{}, err
	}
	event := tui.Event{Sequence: response.GetSequence(), Kind: response.GetKind(), Resource: response.GetResource(), Message: response.GetMessage()}
	if occurredAt := response.GetOccurredAt(); occurredAt != nil {
		event.OccurredAt = occurredAt.AsTime()
	}
	return event, nil
}
func (s dashboardEventStream) Close() error { s.cancel(); return nil }

func dashboardMachine(machine *api.Machine) tui.Machine {
	if machine == nil {
		return tui.Machine{}
	}
	network := machine.GetNetwork()
	return tui.Machine{
		ID: machine.GetId(), Name: machine.GetName(), State: machine.GetState(), Distro: machine.GetDistro(), Architecture: machine.GetArchitecture(), IP: machine.GetIpAddress(),
		CPUs: machine.GetCpus(), MemoryMiB: machine.GetMemoryMib(), DiskGiB: machine.GetDiskGib(), Default: machine.GetDefaultMachine(), System: machine.GetSystem(), Isolated: machine.GetIsolated(),
		Problem: machine.GetProblem(),
		Network: tui.NetworkAttachment{Name: network.GetName(), Identity: network.GetIdentity(), MAC: network.GetMacAddress(), Address: network.GetAddress(), State: network.GetState()},
	}
}

func dashboardHelper(helper *api.HelperStatus) tui.HelperStatus {
	if helper == nil {
		return tui.HelperStatus{}
	}
	return tui.HelperStatus{Available: helper.GetAvailable(), Socket: helper.GetSocket(), Version: helper.GetVersion(), Generation: helper.GetGeneration(), Message: helper.GetMessage()}
}

func dashboardNetwork(network *api.NetworkDefinition) tui.Network {
	if network == nil {
		return tui.Network{}
	}
	result := tui.Network{Name: network.GetName(), Identity: network.GetIdentity(), Mode: network.GetMode(), CIDR: network.GetCidr(), Gateway: network.GetGateway(), DHCPStart: network.GetDhcpStart(), DHCPEnd: network.GetDhcpEnd(), PoolStart: network.GetPoolStart(), PoolEnd: network.GetPoolEnd(), BridgeInterface: network.GetBridgeInterface(), MTU: network.GetMtu(), Healthy: network.GetHealthy(), Machines: make([]tui.Machine, 0, len(network.GetMachines()))}
	for _, machine := range network.GetMachines() {
		result.Machines = append(result.Machines, dashboardMachine(machine))
	}
	return result
}

func dashboardEngine(engine *api.Engine) tui.Engine {
	if engine == nil {
		return tui.Engine{}
	}
	result := tui.Engine{Name: engine.GetName(), State: engine.GetState(), Detail: engine.GetDiagnostic(), Version: engine.GetVersion(), Primary: engine.GetPrimary(), Compatible: engine.GetCompatible(), Clusters: make([]tui.Cluster, 0, len(engine.GetClusters()))}
	for _, cluster := range engine.GetClusters() {
		result.Clusters = append(result.Clusters, tui.Cluster{ID: cluster.GetId(), State: cluster.GetState()})
	}
	return result
}

func dashboardOperation(operation *api.Operation) tui.Operation {
	if operation == nil {
		return tui.Operation{}
	}
	return tui.Operation{ID: operation.GetId(), Resource: operation.GetResource(), State: operation.GetState(), Error: operation.GetError()}
}
