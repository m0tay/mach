package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/version"
	"github.com/m0tay/mach/internal/worker"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthapi "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type server struct {
	api.UnimplementedSystemServiceServer
	api.UnimplementedMachineServiceServer
	api.UnimplementedEngineServiceServer
	metadataMu sync.RWMutex
	probeMu    sync.Mutex
	engineMu   sync.RWMutex
	root       string
	startedAt  *timestamppb.Timestamp
}

func Serve(ctx context.Context, root string) error {
	path := SocketPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return err
	}
	owner := info.Sys().(*syscall.Stat_t).Uid
	if !info.IsDir() || owner != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("controller runtime directory must be owned by the current user and writable only by that user")
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fmt.Errorf("bind controller socket: %w", err)
	}
	defer listener.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}

	rpc := grpc.NewServer(grpc.MaxRecvMsgSize(maxMessageSize), grpc.MaxSendMsgSize(maxMessageSize),
		grpc.UnaryInterceptor(requireDeadline))
	s := &server{root: root, startedAt: timestamppb.Now()}
	api.RegisterSystemServiceServer(rpc, s)
	api.RegisterMachineServiceServer(rpc, s)
	api.RegisterEngineServiceServer(rpc, s)
	healthapi.RegisterHealthServer(rpc, health.NewServer())
	reflection.Register(rpc)
	stop := context.AfterFunc(ctx, rpc.Stop)
	defer stop()
	if err := rpc.Serve(localListener{listener}); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

func requireDeadline(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, status.Error(codes.InvalidArgument, "unary RPC requires a deadline")
	}
	return next(ctx, req)
}

func (s *server) Status(context.Context, *api.StatusRequest) (*api.StatusResponse, error) {
	return &api.StatusResponse{
		Version: version.Version, State: "ready", SocketPath: SocketPath(s.root), StartedAt: s.startedAt,
	}, nil
}

func (s *server) Doctor(ctx context.Context, _ *api.DoctorRequest) (*api.DoctorResponse, error) {
	if !s.probeMu.TryLock() {
		return nil, status.Error(codes.Unavailable, "a native worker probe is already running")
	}
	defer s.probeMu.Unlock()

	executable, err := os.Executable()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "worker-probe")
	cmd.Args[0] = "machd"
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) != 0 {
			return nil, status.Errorf(codes.Unavailable, "native worker: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, status.Errorf(codes.Unavailable, "native worker: %v", err)
	}
	var capabilities worker.Capabilities
	if err := json.Unmarshal(output, &capabilities); err != nil {
		return nil, status.Error(codes.Internal, "native worker returned invalid capabilities")
	}
	if capabilities.MinimumCPUs == 0 || capabilities.MinimumCPUs > capabilities.MaximumCPUs ||
		capabilities.MinimumMemoryBytes == 0 || capabilities.MinimumMemoryBytes > capabilities.MaximumMemoryBytes {
		return nil, status.Error(codes.Internal, "native worker returned invalid resource limits")
	}
	return &api.DoctorResponse{
		MinimumCpus: capabilities.MinimumCPUs, MaximumCpus: capabilities.MaximumCPUs,
		MinimumMemoryBytes: capabilities.MinimumMemoryBytes, MaximumMemoryBytes: capabilities.MaximumMemoryBytes,
	}, nil
}

func (s *server) WatchEvents(req *api.WatchEventsRequest, stream grpc.ServerStreamingServer[api.WatchEventsResponse]) error {
	// A controller has one event until lifecycle mutations are implemented.
	if req.GetAfterSequence() > 1 {
		return status.Error(codes.OutOfRange, "sequence is newer than the controller event history")
	}
	if req.GetAfterSequence() == 0 {
		if err := stream.Send(&api.WatchEventsResponse{
			Sequence: 1, OccurredAt: s.startedAt, Kind: "controller.started", Resource: "machd",
		}); err != nil {
			return err
		}
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (s *server) ListMachines(_ context.Context, req *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	result := &api.ListMachinesResponse{Machines: make([]*api.Machine, 0, len(state.Machines))}
	for _, m := range state.Machines {
		if req.GetIncludeSystem() || !m.IsSystem() {
			result.Machines = append(result.Machines, snapshot(state.Config, m))
		}
	}
	return result, nil
}

func (s *server) GetMachine(_ context.Context, req *api.GetMachineRequest) (*api.GetMachineResponse, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	name := req.GetName()
	if name == "" {
		name = state.Config.DefaultMachine
	}
	if name == "" {
		return nil, status.Error(codes.NotFound, "no default machine configured")
	}
	for _, m := range state.Machines {
		if strings.EqualFold(m.Config.Name, name) || strings.EqualFold(m.ID, name) {
			return &api.GetMachineResponse{Machine: snapshot(state.Config, m)}, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "machine %q not found", name)
}

func (s *server) Migrate(ctx context.Context, req *api.MigrateRequest) (*api.MigrateResponse, error) {
	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	result, err := migrateMetadata(s.root, req.GetRollback())
	if errors.Is(err, errMigrationConflict) {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return &api.MigrateResponse{SchemaVersion: result.schema, BackupPath: result.backup, Changed: result.changed}, nil
}

func (s *server) load() (legacy.State, error) {
	s.metadataMu.RLock()
	defer s.metadataMu.RUnlock()
	state, err := legacy.Load(s.root)
	if err != nil {
		return legacy.State{}, status.Error(codes.FailedPrecondition, err.Error())
	}
	return state, nil
}

func snapshot(config legacy.Config, m legacy.Machine) *api.Machine {
	return &api.Machine{
		Id: m.ID, Name: m.Config.Name, Distro: m.Config.Distro, Architecture: m.Config.Architecture,
		Cpus: m.Config.CPUs, MemoryMib: m.Config.MemoryMiB, DiskGib: m.Config.DiskGiB,
		Isolated: m.Config.Isolated, System: m.IsSystem(), DefaultMachine: m.Config.Name == config.DefaultMachine,
		State: "unknown",
	}
}

const RequestTimeout = 5 * time.Second
