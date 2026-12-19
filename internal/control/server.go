package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/m0tay/mach/internal/fdpass"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/logx"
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
	metadataMu       sync.RWMutex
	networkMu        sync.Mutex
	orphanedNetworks map[string]bool
	// pendingCreates holds names reserved by creates still copying their disk
	// outside metadataMu; guarded by metadataMu.
	pendingCreates map[string]struct{}
	// imageMu serialises prepared-image downloads, so concurrent creates of
	// one distro download it once without holding metadataMu.
	imageMu        sync.Mutex
	probeMu        sync.Mutex
	engineMu       sync.RWMutex
	dnsMu          sync.Mutex
	root           string
	startedAt      *timestamppb.Timestamp
	events         eventHistory
	nativeWorkers  bool
	fixtureWorkers bool
	guestAgent     []byte
	dockerBackend  dockerBackend
	dockerRelay    *managedDockerRelay
	k3sRelay       *managedTCPRelay
	builderRelay   *linuxBuilderRelay
	builderError   string
	portForwarding *managedPortForwarding
	dns            *managedDNS
	dnsAddress     string
	workers        workerRegistry
	restoreMu      sync.Mutex
	restoreLoaded  bool
	restoreIDs     map[string]struct{}
	bootGateMu     sync.Mutex
	bootGate       *bootGate
	ephemeral      chan struct{}
	ephemeralDone  sync.WaitGroup
	fds            *fdpass.Registry
}

var (
	serverActivatedListener = activatedListener
	serverListenLocal       = listenLocal
	serverDoctorExecutable  = os.Executable
	serverDoctorCommand     = exec.CommandContext
)

func Serve(ctx context.Context, root string) (err error) {
	_, closeLog := logx.Setup(root, logx.ControllerFile, "machd", version.Version)
	defer closeLog()
	defer logx.Recover("control.Serve")
	logx.From(ctx).Info("controller starting", "root", root, "socket", SocketPath(root))
	err = serve(ctx, root, false)
	logx.From(ctx).Info("controller stopped", "reason", errorString(err))
	return err
}

func ServeFixtureWorkers(ctx context.Context, root string) (err error) {
	_, closeLog := logx.Setup(root, logx.ControllerFile, "machd", version.Version)
	defer closeLog()
	defer logx.Recover("control.ServeFixtureWorkers")
	err = serve(ctx, root, true)
	return err
}

func errorString(err error) string {
	if err == nil {
		return "clean shutdown"
	}
	return err.Error()
}

func serve(ctx context.Context, root string, fixtureWorkers bool) error {
	path := SocketPath(root)
	listener, err := serverActivatedListener(path)
	activated := listener != nil
	if err == nil && listener == nil {
		listener, err = serverListenLocal(path)
	}
	if err != nil {
		return err
	}
	defer listener.Close()
	tuneMemory(ctx)
	nativeWorkers := runtime.GOOS == "darwin" && runtime.GOARCH == "arm64"
	if nativeWorkers {
		if err := recoverEphemeralScratch(root); err != nil {
			return err
		}
	}
	_, configErr := legacy.Load(root)

	rpc := grpc.NewServer(grpc.MaxRecvMsgSize(maxMessageSize), grpc.MaxSendMsgSize(maxMessageSize),
		grpc.ChainUnaryInterceptor(requireDeadline, logx.UnaryServerInterceptor()),
		grpc.ChainStreamInterceptor(logx.StreamServerInterceptor()),
		grpc.InitialWindowSize(streamWindow), grpc.InitialConnWindowSize(2*streamWindow))
	bootLimit := defaultBootConcurrency
	if state, err := legacy.Load(root); err == nil {
		bootLimit = configuredBootConcurrency(state.Config)
	}
	s := &server{
		root: root, startedAt: timestamppb.Now(), nativeWorkers: nativeWorkers,
		fixtureWorkers: fixtureWorkers, bootGate: newBootGate(bootLimit), ephemeral: make(chan struct{}, 8), dnsAddress: DNSAddress(),
	}
	s.fds = fdpass.NewRegistry(30 * time.Second)
	defer s.fds.Close()
	fdl, err := serverListenLocal(FDSocketPath(root))
	if err != nil {
		s.events.publish("transfer.fd_unavailable", "machd", err.Error(), timestamppb.Now())
	} else {
		defer fdl.Close()
		go fdpass.ServeListener(fdl, s.fds)
	}
	if configErr != nil {
		s.events.publish("controller.config_error", "config", configErr.Error(), timestamppb.Now())
	} else if state, loadErr := legacy.Load(root); loadErr == nil && state.Config.DNSEnabled {
		s.dnsMu.Lock()
		startErr := s.startDNSLocked()
		s.dnsMu.Unlock()
		if startErr != nil {
			s.events.publish("dns.unavailable", "mach.local", startErr.Error(), timestamppb.Now())
		}
	}
	defer func() {
		s.dnsMu.Lock()
		_ = s.stopDNSLocked(context.Background())
		s.dnsMu.Unlock()
		s.engineMu.Lock()
		s.stopLinuxBuilderRelay()
		s.stopManagedPortForwarding()
		_ = s.stopManagedK3sRelay(context.Background())
		_ = s.stopManagedDockerRelay(context.Background())
		s.engineMu.Unlock()
		s.bootGateFor(legacy.Config{}).close()
		s.workers.close()
		s.ephemeralDone.Wait()
	}()
	s.events.publish("controller.started", "machd", "", s.startedAt)
	logx.From(ctx).Info("controller listening", "socket", path, "launchd", activated)
	api.RegisterSystemServiceServer(rpc, s)
	api.RegisterMachineServiceServer(rpc, s)
	api.RegisterEngineServiceServer(rpc, s)
	healthapi.RegisterHealthServer(rpc, health.NewServer())
	reflection.Register(rpc)
	s.removeBuilderMachines()
	go func() {
		s.restoreOnStartup(ctx)
		s.restoreLinuxBuilder(ctx)
	}()
	stop := context.AfterFunc(ctx, rpc.Stop)
	defer stop()
	if err := rpc.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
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
	if _, err := s.load(); err != nil {
		return nil, err
	}
	return &api.StatusResponse{
		Version: version.Version, State: "ready", SocketPath: SocketPath(s.root), StartedAt: s.startedAt,
		ManagedVmCreation: s.managedVMCreation(),
	}, nil
}

func (s *server) Doctor(ctx context.Context, _ *api.DoctorRequest) (*api.DoctorResponse, error) {
	if _, err := s.load(); err != nil {
		return nil, err
	}
	if !s.probeMu.TryLock() {
		return nil, status.Error(codes.Unavailable, "a native worker probe is already running")
	}
	defer s.probeMu.Unlock()

	executable, err := serverDoctorExecutable()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	cmd := serverDoctorCommand(ctx, executable, "worker-probe")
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

func (s *server) ListMachines(_ context.Context, req *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	result := &api.ListMachinesResponse{Machines: make([]*api.Machine, 0, len(state.Machines))}
	for _, m := range state.Machines {
		if m.IsSystem() && !req.GetIncludeSystem() {
			continue
		}
		result.Machines = append(result.Machines, s.snapshot(state.Config, m))
	}
	for _, broken := range state.Broken {
		if isProtectedName(broken.Name) && !req.GetIncludeSystem() {
			continue
		}
		result.Machines = append(result.Machines, brokenSnapshot(state.Config, broken))
	}
	return result, nil
}

// brokenSnapshot describes a machine whose descriptor cannot be read.
func brokenSnapshot(config legacy.Config, broken legacy.BrokenMachine) *api.Machine {
	return &api.Machine{
		Name: broken.Name, State: "broken", Problem: broken.Err.Error(),
		System: isProtectedName(broken.Name), DefaultMachine: strings.EqualFold(broken.Name, config.DefaultMachine),
	}
}

// brokenMachineError explains why a machine cannot be used and how to recover.
func brokenMachineError(broken legacy.BrokenMachine, isDefault bool) error {
	subject := fmt.Sprintf("machine %q", broken.Name)
	next := "repair or remove " + broken.Directory
	if isDefault {
		subject = fmt.Sprintf("default machine %q", broken.Name)
		next += ", or choose another default with 'machctl vm default NAME'"
	}
	return status.Errorf(codes.FailedPrecondition, "%s is broken (%v); %s", subject, broken.Err, next)
}

func (s *server) GetMachine(_ context.Context, req *api.GetMachineRequest) (*api.GetMachineResponse, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	name := req.GetName()
	isDefault := name == ""
	if isDefault {
		name = state.Config.DefaultMachine
	}
	if name == "" {
		return nil, status.Error(codes.NotFound, NoDefaultMachineMessage)
	}
	for _, m := range state.Machines {
		if strings.EqualFold(m.Config.Name, name) || strings.EqualFold(m.ID, name) {
			return &api.GetMachineResponse{Machine: s.snapshot(state.Config, m)}, nil
		}
	}
	if broken, ok := state.FindBroken(name); ok {
		return nil, brokenMachineError(broken, isDefault)
	}
	if isDefault {
		return nil, status.Errorf(codes.NotFound, MissingDefaultMachineMessage, name)
	}
	return nil, status.Errorf(codes.NotFound, "machine %q not found", name)
}

func (s *server) Migrate(ctx context.Context, req *api.MigrateRequest) (*api.MigrateResponse, error) {
	unlock := s.lockMetadata(ctx, "migrate")
	defer unlock()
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
	if result.changed {
		kind := "metadata.migrated"
		if req.GetRollback() {
			kind = "metadata.rolled_back"
		}
		s.events.publish(kind, "config.yaml", "", timestamppb.Now())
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

func (s *server) snapshot(config legacy.Config, m legacy.Machine) *api.Machine {
	state, ipAddress := s.workers.snapshot(m.ID)
	if state == "unknown" {
		state = "stopped"
	}
	if state == "running" && ipAddress == "" {
		ipAddress = s.probeWorkerIP(m.ID)
	}
	machine := &api.Machine{
		Id: m.ID, Name: m.Config.Name, Distro: m.Config.Distro, Architecture: m.Config.Architecture,
		Cpus: m.Config.CPUs, MemoryMib: m.Config.MemoryMiB, DiskGib: m.Config.DiskGiB,
		Isolated: m.Config.Isolated, System: m.IsSystem(), DefaultMachine: m.Config.Name == config.DefaultMachine,
		State: state, IpAddress: ipAddress,
	}
	machine.Network = networkAttachmentForMachine(s, m, ipAddress)
	if shares, err := ReadHostShares(m.Directory); err == nil {
		for _, share := range shares {
			machine.Shares = append(machine.Shares, &api.HostShare{Path: share.Path, ReadOnly: share.ReadOnly})
		}
	}
	return machine
}

const RequestTimeout = 5 * time.Second
const NoDefaultMachineMessage = "no default machine configured"

// MissingDefaultMachineMessage reports a default that names a VM which no
// longer exists (deleted outside Mach, or the config was edited by hand).
const MissingDefaultMachineMessage = "default machine %q no longer exists; choose another with 'machctl vm default NAME'"

func (s *server) managedVMCreation() bool {
	return s.nativeWorkers
}
