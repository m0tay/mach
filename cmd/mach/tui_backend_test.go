package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type dashboardTestServer struct {
	api.UnimplementedMachineServiceServer
	api.UnimplementedEngineServiceServer
	api.UnimplementedSystemServiceServer

	listMachines *api.ListMachinesRequest
	getMachine   *api.GetMachineRequest
	create       *api.CreateMachineRequest
	clone        *api.CloneMachineRequest
	rename       *api.RenameMachineRequest
	start        *api.StartMachineRequest
	stop         *api.StopMachineRequest
	delete       *api.DeleteMachineRequest
	defaultVM    *api.SetDefaultMachineRequest
	logs         *api.StreamMachineLogsRequest
	network      *api.GetNetworkRequest
	engine       *api.GetEngineRequest
	engineState  *api.SetEngineStateRequest
	engineLogs   *api.EngineLogsRequest
	config       *api.SetConfigRequest
	events       *api.WatchEventsRequest
	transfer     *api.TransferStart
}

func dashboardTestOperation() *api.Operation {
	return &api.Operation{Id: "op", Resource: "dev", State: "queued"}
}
func dashboardMachineResponse() *api.Machine {
	return &api.Machine{Id: "id", Name: "dev", State: "running", Distro: "debian", Architecture: "arm64", Cpus: 2, MemoryMib: 2048, DiskGib: 20, DefaultMachine: true, Network: &api.NetworkAttachment{Name: "nat", Address: "192.0.2.2"}}
}

func (s *dashboardTestServer) ListMachines(_ context.Context, request *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	s.listMachines = request
	return &api.ListMachinesResponse{Machines: []*api.Machine{dashboardMachineResponse()}}, nil
}
func (s *dashboardTestServer) GetMachine(_ context.Context, request *api.GetMachineRequest) (*api.GetMachineResponse, error) {
	s.getMachine = request
	return &api.GetMachineResponse{Machine: dashboardMachineResponse()}, nil
}
func (s *dashboardTestServer) CreateMachine(_ context.Context, request *api.CreateMachineRequest) (*api.CreateMachineResponse, error) {
	s.create = request
	return &api.CreateMachineResponse{Operation: dashboardTestOperation()}, nil
}
func (s *dashboardTestServer) CloneMachine(_ context.Context, request *api.CloneMachineRequest) (*api.CloneMachineResponse, error) {
	s.clone = request
	return &api.CloneMachineResponse{Operation: dashboardTestOperation()}, nil
}
func (s *dashboardTestServer) RenameMachine(_ context.Context, request *api.RenameMachineRequest) (*api.RenameMachineResponse, error) {
	s.rename = request
	return &api.RenameMachineResponse{Operation: dashboardTestOperation()}, nil
}
func (s *dashboardTestServer) StartMachine(_ context.Context, request *api.StartMachineRequest) (*api.StartMachineResponse, error) {
	s.start = request
	return &api.StartMachineResponse{Operation: dashboardTestOperation()}, nil
}
func (s *dashboardTestServer) StopMachine(_ context.Context, request *api.StopMachineRequest) (*api.StopMachineResponse, error) {
	s.stop = request
	return &api.StopMachineResponse{Operation: dashboardTestOperation()}, nil
}
func (s *dashboardTestServer) DeleteMachine(_ context.Context, request *api.DeleteMachineRequest) (*api.DeleteMachineResponse, error) {
	s.delete = request
	return &api.DeleteMachineResponse{Operation: dashboardTestOperation()}, nil
}
func (s *dashboardTestServer) SetDefaultMachine(_ context.Context, request *api.SetDefaultMachineRequest) (*api.SetDefaultMachineResponse, error) {
	s.defaultVM = request
	return &api.SetDefaultMachineResponse{Machine: dashboardMachineResponse()}, nil
}
func (s *dashboardTestServer) StreamMachineLogs(request *api.StreamMachineLogsRequest, stream grpc.ServerStreamingServer[api.StreamMachineLogsResponse]) error {
	s.logs = request
	return stream.Send(&api.StreamMachineLogsResponse{Data: []byte("log\n")})
}
func (s *dashboardTestServer) ListNetworks(context.Context, *api.ListNetworksRequest) (*api.ListNetworksResponse, error) {
	return &api.ListNetworksResponse{Helper: &api.HelperStatus{Available: true}, Networks: []*api.NetworkDefinition{{Name: "lan", Mode: "shared", Healthy: true, Machines: []*api.Machine{dashboardMachineResponse()}}}}, nil
}
func (s *dashboardTestServer) GetNetwork(_ context.Context, request *api.GetNetworkRequest) (*api.GetNetworkResponse, error) {
	s.network = request
	return &api.GetNetworkResponse{Network: &api.NetworkDefinition{Name: request.GetName(), Healthy: true}}, nil
}
func (s *dashboardTestServer) ListEngines(context.Context, *api.ListEnginesRequest) (*api.ListEnginesResponse, error) {
	return &api.ListEnginesResponse{Engines: []*api.Engine{{Name: "docker", State: "running"}, {Name: "k3s", State: "running"}}}, nil
}
func (s *dashboardTestServer) GetEngine(_ context.Context, request *api.GetEngineRequest) (*api.GetEngineResponse, error) {
	s.engine = request
	return &api.GetEngineResponse{Engine: &api.Engine{Name: request.GetName(), State: "running"}}, nil
}
func (s *dashboardTestServer) SetEngineState(_ context.Context, request *api.SetEngineStateRequest) (*api.SetEngineStateResponse, error) {
	s.engineState = request
	return &api.SetEngineStateResponse{Operation: dashboardTestOperation()}, nil
}
func (s *dashboardTestServer) EngineLogs(_ context.Context, request *api.EngineLogsRequest) (*api.EngineLogsResponse, error) {
	s.engineLogs = request
	return &api.EngineLogsResponse{Text: "journal"}, nil
}
func (s *dashboardTestServer) GetConfig(context.Context, *api.GetConfigRequest) (*api.GetConfigResponse, error) {
	return &api.GetConfigResponse{Entries: []*api.ConfigEntry{{Key: "dns.enabled", Value: "false"}}}, nil
}
func (s *dashboardTestServer) SetConfig(_ context.Context, request *api.SetConfigRequest) (*api.SetConfigResponse, error) {
	s.config = request
	return &api.SetConfigResponse{}, nil
}
func (s *dashboardTestServer) Status(context.Context, *api.StatusRequest) (*api.StatusResponse, error) {
	return &api.StatusResponse{Version: "0.22.0", State: "ready", SocketPath: "socket", StartedAt: timestamppb.Now(), ManagedVmCreation: true}, nil
}
func (s *dashboardTestServer) Doctor(context.Context, *api.DoctorRequest) (*api.DoctorResponse, error) {
	return &api.DoctorResponse{MinimumCpus: 1, MaximumCpus: 4, MinimumMemoryBytes: 1, MaximumMemoryBytes: 2}, nil
}
func (s *dashboardTestServer) WatchEvents(request *api.WatchEventsRequest, stream grpc.ServerStreamingServer[api.WatchEventsResponse]) error {
	s.events = request
	return stream.Send(&api.WatchEventsResponse{Sequence: 8, Kind: "machine", Resource: "dev", Message: "ready"})
}
func (s *dashboardTestServer) Transfer(stream grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse]) error {
	request, err := stream.Recv()
	if err != nil {
		return err
	}
	s.transfer = request.GetStart()
	if s.transfer.GetUpload() {
		for {
			_, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
	return stream.Send(&api.TransferResponse{Data: []byte("download bytes")})
}

func startDashboardTestServer(t *testing.T) (*dashboardTestServer, *grpc.ClientConn) {
	t.Helper()
	// Unix socket paths are length-limited; nix develop's TMPDIR is too long.
	root, err := os.MkdirTemp("/private/tmp", "mtb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.MkdirAll(filepath.Dir(control.SocketPath(root)), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", control.SocketPath(root))
	if err != nil {
		t.Fatal(err)
	}
	server, controller := grpc.NewServer(), &dashboardTestServer{}
	api.RegisterMachineServiceServer(server, controller)
	api.RegisterEngineServiceServer(server, controller)
	api.RegisterSystemServiceServer(server, controller)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	conn, err := control.Connect(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return controller, conn
}

func TestDashboardBackendMapsControllerRequests(t *testing.T) {
	controller, conn := startDashboardTestServer(t)
	backend := dashboardBackend{conn: conn}
	ctx := t.Context()
	if machines, err := backend.ListMachines(ctx, tui.MachineListRequest{IncludeSystem: true}); err != nil || len(machines) != 1 || !controller.listMachines.GetIncludeSystem() {
		t.Fatalf("ListMachines() = %#v, %v", machines, err)
	}
	if _, err := backend.GetMachine(ctx, "dev"); err != nil || !controller.getMachine.GetIncludeNetwork() {
		t.Fatalf("GetMachine() = %v, request %#v", err, controller.getMachine)
	}
	_, _ = backend.CreateMachine(ctx, tui.CreateMachineRequest{Name: "new", Distro: "alpine", Image: "image", CPUs: 3, MemoryMiB: 4, DiskGiB: 5, Network: "lan", Isolated: true, ShareUsers: true})
	_, _ = backend.CloneMachine(ctx, tui.CloneMachineRequest{Source: "dev", Name: "copy"})
	_, _ = backend.RenameMachine(ctx, tui.RenameMachineRequest{Name: "dev", NewName: "new"})
	_, _ = backend.StartMachine(ctx, "dev")
	_, _ = backend.StopMachine(ctx, tui.StopMachineRequest{Name: "dev", Force: true})
	_, _ = backend.DeleteMachine(ctx, tui.DeleteMachineRequest{Name: "dev", Force: true})
	_, _ = backend.SetDefaultMachine(ctx, "dev")
	if controller.create.GetNetwork() != "lan" || !controller.create.GetShareUsers() || controller.clone.GetSource() != "dev" || controller.rename.GetNewName() != "new" || controller.start.GetName() != "dev" || !controller.stop.GetForce() || !controller.delete.GetForce() || controller.defaultVM.GetName() != "dev" {
		t.Fatalf("machine mappings were incomplete: %#v %#v %#v %#v %#v %#v %#v", controller.create, controller.clone, controller.rename, controller.start, controller.stop, controller.delete, controller.defaultVM)
	}
	if _, err := backend.GetNetwork(ctx, "lan"); err != nil || controller.network.GetName() != "lan" {
		t.Fatalf("GetNetwork() = %v, %#v", err, controller.network)
	}
	if _, err := backend.GetEngine(ctx, "docker"); err != nil || !controller.engine.GetIncludeClusters() {
		t.Fatalf("GetEngine() = %v, %#v", err, controller.engine)
	}
	_, _ = backend.SetEngineState(ctx, "docker", "running")
	if text, err := backend.EngineLogs(ctx, "k3s", 42); err != nil || text != "journal" || controller.engineLogs.GetName() != "k3s" || controller.engineLogs.GetLines() != 42 || controller.engineState.GetDesiredState() != "running" {
		t.Fatalf("engine mappings = %q, %v, %#v, %#v", text, err, controller.engineLogs, controller.engineState)
	}
	if _, err := backend.SetDNSEnabled(ctx, false); err != nil || controller.config.GetKey() != "dns.enabled" {
		t.Fatalf("SetDNSEnabled() = %v, %#v", err, controller.config)
	}
	if report, err := backend.Doctor(ctx); err != nil || len(report.Checks) != 3 || report.MaximumCPUs != 4 {
		t.Fatalf("Doctor() = %#v, %v", report, err)
	}
	stream, err := backend.WatchEvents(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	event, err := stream.Recv()
	if err != nil || event.Sequence != 8 || controller.events.GetAfterSequence() != 7 {
		t.Fatalf("WatchEvents() = %#v, %v, %#v", event, err, controller.events)
	}
	_ = stream.Close()
	logs, err := backend.MachineLogs(ctx, tui.MachineLogRequest{Machine: "dev", Source: tui.MachineLogPreviousConsole, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	if text, err := logs.Recv(); err != nil || text != "log\n" || !controller.logs.GetConsole() || !controller.logs.GetPrevious() || !controller.logs.GetFollow() {
		t.Fatalf("MachineLogs() = %q, %v, %#v", text, err, controller.logs)
	}
	_ = logs.Close()
}

func TestDashboardBackendTransfersAreAtomic(t *testing.T) {
	controller, conn := startDashboardTestServer(t)
	backend := dashboardBackend{conn: conn}
	directory := t.TempDir()
	target := filepath.Join(directory, "download")
	request := tui.TransferRequest{Machine: "dev", LocalPath: target, GuestPath: "/tmp/file"}
	if _, err := backend.Download(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "download bytes" || controller.transfer.GetPath() != "/tmp/file" {
		t.Fatalf("download = %q, %v, %#v", content, err, controller.transfer)
	}
	if _, err := backend.Download(t.Context(), request); err == nil {
		t.Fatal("Download() replaced an existing file without overwrite")
	}
	input := filepath.Join(directory, "upload")
	if err := os.WriteFile(input, []byte("upload bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Upload(t.Context(), tui.TransferRequest{Machine: "dev", LocalPath: input, GuestPath: "/tmp/input"}); err != nil || !controller.transfer.GetUpload() {
		t.Fatalf("Upload() = %v, %#v", err, controller.transfer)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := backend.Download(canceled, tui.TransferRequest{Machine: "dev", LocalPath: filepath.Join(directory, "canceled"), GuestPath: "/tmp/file"}); err == nil {
		t.Fatal("Download() succeeded with a canceled context")
	}
	if matches, err := filepath.Glob(filepath.Join(directory, ".canceled.mach-*")); err != nil || len(matches) != 0 {
		t.Fatalf("canceled transfer left temporary files: %v, %v", matches, err)
	}
}

func TestDashboardBackendShellCommand(t *testing.T) {
	cmd := (dashboardBackend{}).ShellCommand("dev")
	if cmd == nil || len(cmd.Args) != 3 || cmd.Args[0] != "mach" || cmd.Args[1] != "-m" || cmd.Args[2] != "dev" {
		t.Fatalf("ShellCommand() = %#v", cmd)
	}
}
