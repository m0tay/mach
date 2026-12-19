package control

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/logx"
	"github.com/m0tay/mach/internal/networkhelper"
	"github.com/m0tay/mach/internal/sshclient"
	"github.com/m0tay/mach/internal/worker"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type managedWorker struct {
	process              *os.Process
	done                 chan struct{}
	readyDone            chan struct{}
	readyOnce            sync.Once
	bootRelease          func()
	retryClaimed         bool
	agentStartupTimedOut bool
	exitCode             int
	machineID            string
	logPath              string
	directory            string
	stopping             bool
	ready                bool
	ipAddress            string
	guestConn            *grpc.ClientConn // verified, shared guest connection; guarded by workerRegistry.mu
	networkClient        *networkhelper.Client
	networkDegraded      bool
	escalation           *time.Timer // hard-kill fallback armed by the first graceful stop
}

// workerStopGrace bounds a graceful worker stop. The worker gives the guest
// 30 s to power off and then up to 15 s for Virtualization.framework's forced
// stop; past this the controller kills the worker, which ends its VM.
var workerStopGrace = 50 * time.Second

const agentStartupTimeoutExitCode = worker.AgentStartupTimeoutExitCode

type workerRegistry struct {
	mu            sync.Mutex
	byID          map[string]*managedWorker
	stopRequested map[string]bool
	closing       bool
}

func (s *server) StartMachine(ctx context.Context, req *api.StartMachineRequest) (response *api.StartMachineResponse, resultErr error) {
	started, finish := lifecycleBegin(ctx, "start", "name", req.GetName())
	defer func() { finish(resultErr) }()
	result, err := s.GetMachine(ctx, &api.GetMachineRequest{Name: req.GetName()})
	if err != nil {
		return nil, err
	}
	_, err = s.startWorker(ctx, result.GetMachine())
	if err != nil {
		return nil, err
	}
	lifecycleStep(ctx, "start", "worker start", started, "machine", result.GetMachine().GetName())
	return &api.StartMachineResponse{Operation: &api.Operation{
		Resource: result.GetMachine().GetName(), State: s.workers.state(result.GetMachine().GetId()),
	}}, nil
}

func (s *server) startWorker(ctx context.Context, machine *api.Machine) (*managedWorker, error) {
	s.clearStopRequest(machine.GetId())
	return s.startWorkerMode(ctx, machine, false)
}

func (s *server) startWorkerRetry(ctx context.Context, machine *api.Machine) (*managedWorker, error) {
	return s.startWorkerMode(ctx, machine, false)
}

// startProtectedLegacyWorker is reserved for an explicit engine lifecycle.
// The public VM API always calls startWorker and cannot enable this exception.
func (s *server) startProtectedLegacyWorker(ctx context.Context, machine *api.Machine) (*managedWorker, error) {
	s.clearStopRequest(machine.GetId())
	return s.startWorkerMode(ctx, machine, true)
}

func (s *server) startProtectedLegacyWorkerRetry(ctx context.Context, machine *api.Machine) (*managedWorker, error) {
	return s.startWorkerMode(ctx, machine, true)
}

func (s *server) startWorkerMode(ctx context.Context, machine *api.Machine, protectedLegacy bool) (*managedWorker, error) {
	if machine.GetSystem() && !protectedLegacy {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure requires its engine lifecycle")
	}
	if protectedLegacy && !machine.GetSystem() {
		return nil, status.Error(codes.FailedPrecondition, "engine lifecycle requires protected infrastructure")
	}
	if !s.nativeWorkers {
		return nil, status.Error(codes.Unavailable, "native VM workers require Apple Silicon macOS")
	}
	s.metadataMu.RLock()
	metadataLocked := true
	defer func() {
		if metadataLocked {
			s.metadataMu.RUnlock()
		}
	}()
	registry := &s.workers
	registry.mu.Lock()
	if ctx.Err() != nil || registry.closing {
		registry.mu.Unlock()
		return nil, status.Error(codes.Unavailable, "controller is shutting down or the request expired")
	}
	id := machine.GetId()
	if registry.stopRequested != nil && registry.stopRequested[id] {
		registry.mu.Unlock()
		return nil, status.Error(codes.Aborted, "worker start was canceled by a stop request")
	}
	if existing := registry.byID[id]; existing != nil {
		if existing.stopping {
			registry.mu.Unlock()
			return nil, status.Error(codes.Aborted, "worker is stopping")
		}
		registry.mu.Unlock()
		return existing, nil
	}
	if len(registry.byID) >= 32 {
		registry.mu.Unlock()
		return nil, status.Error(codes.ResourceExhausted, "native VM worker limit reached")
	}
	registry.mu.Unlock()
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err := checkQuiescent(state); err != nil {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	var selected *legacy.Machine
	for index := range state.Machines {
		descriptor := &state.Machines[index]
		if descriptor.ID != id {
			continue
		}
		if selected != nil {
			return nil, status.Error(codes.FailedPrecondition, "machine identity is duplicated in controller metadata")
		}
		selected = descriptor
	}
	if selected == nil {
		return nil, status.Error(codes.NotFound, "machine metadata disappeared")
	}
	if selected.Config.Name != machine.GetName() || selected.IsSystem() != machine.GetSystem() {
		return nil, status.Error(codes.Aborted, "machine identity changed after selection")
	}
	directory := selected.Directory
	root, rootErr := filepath.EvalSymlinks(s.root)
	disk, diskErr := filepath.EvalSymlinks(filepath.Join(directory, "disk.raw"))
	if rootErr != nil || diskErr != nil {
		if errors.Is(diskErr, fs.ErrNotExist) {
			return nil, status.Errorf(codes.FailedPrecondition, "machine %q has no disk at %s; restore disk.raw or delete the VM with 'machctl vm rm %s'", selected.Config.Name, filepath.Join(directory, "disk.raw"), selected.Config.Name)
		}
		return nil, status.Errorf(codes.FailedPrecondition, "resolve VM disk: %v", errors.Join(rootErr, diskErr))
	}
	relative, err := filepath.Rel(root, disk)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return nil, status.Error(codes.FailedPrecondition, "VM disk must be inside the controller state directory")
	}
	lease, err := waitPersistentWorkerLease(ctx, s.root, id)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	executable, err := os.Executable()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	log, err := os.CreateTemp(filepath.Join(s.root, "run"), workerLogPrefix(id)+time.Now().UTC().Format("20060102T150405.000000000Z")+"-*.log")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	defer log.Close()
	workerCommand := "worker-agent-bootstrap"
	needsLegacyBootstrap := true
	var bootstrapMAC net.HardwareAddr
	var bootstrapBaseline legacy.LeaseBaseline
	var bootstrapAgent []byte
	var bootstrapIdentity guestIdentity
	var networkClient *networkhelper.Client
	var networkFD *os.File
	var networkDefinition *networkhelper.Network
	networkAttached := false
	defer func() {
		if !networkAttached {
			if networkFD != nil {
				_ = networkFD.Close()
			}
			if networkClient != nil {
				_ = networkClient.Close()
			}
		}
	}()
	managed, err := isManagedDisk(directory, id)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "inspect managed disk: %v", err)
	}
	marker, markerErr := networkMarkerForMachine(directory)
	if markerErr != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "inspect %s: %v", machineNetworkFile, markerErr)
	}
	if marker != nil {
		if !managed || machine.GetIsolated() || protectedLegacy {
			return nil, status.Error(codes.FailedPrecondition, "named networks require a managed, non-isolated VM")
		}
		if err := checkRetiredVMNet(directory); err != nil {
			return nil, err
		}
		var networks []networkhelper.Network
		networkClient, _, networks, err = openNetworkHelper(ctx)
		if err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "named network %q is unavailable: %v; create or start the VM without --network to use NAT", marker.Name, err)
		}
		for index := range networks {
			if networks[index].Name == marker.Name {
				networkDefinition = &networks[index]
				break
			}
		}
		if networkDefinition == nil || networkDefinition.Identity != marker.Identity {
			s.setNetworkOrphaned(id, true)
			return nil, status.Errorf(codes.FailedPrecondition, "named network %q is orphaned: its helper definition no longer matches the VM; recreate the VM with --network NAME", marker.Name)
		}
		if !networkDefinition.Healthy {
			return nil, status.Errorf(codes.FailedPrecondition, "named network %q is unhealthy; retry after the helper becomes healthy", marker.Name)
		}
		if (networkDefinition.Mode == "bridged") != (marker.Address == "") {
			s.setNetworkOrphaned(id, true)
			return nil, status.Errorf(codes.FailedPrecondition, "named network %q is orphaned: its mode or address pool changed; recreate the VM with --network NAME", marker.Name)
		}
		checkCtx, cancel := boundedNetworkContext(ctx)
		_, err = networkClient.Hello(checkCtx)
		cancel()
		if err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "named network %q became unavailable: %v", marker.Name, err)
		}
		parsedMAC, parseErr := net.ParseMAC(marker.MAC)
		if parseErr != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "parse named network MAC: %v", parseErr)
		}
		attachCtx, cancel := boundedNetworkContext(ctx)
		attached, fd, attachErr := networkClient.Attach(attachCtx, marker.Name, id, parsedMAC)
		cancel()
		if attachErr != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "attach named network %q: %v", marker.Name, attachErr)
		}
		if attached.Network.Identity != marker.Identity || attached.MTU != networkDefinition.MTU {
			_ = fd.Close()
			return nil, status.Errorf(codes.FailedPrecondition, "named network %q returned incompatible attachment metadata", marker.Name)
		}
		networkFD = fd
		s.setNetworkOrphaned(id, false)
	}
	if managed {
		machinesRoot, err := filepath.EvalSymlinks(state.Config.MachinesDir)
		if err != nil || disk != filepath.Join(machinesRoot, machine.GetName(), "disk.raw") {
			return nil, status.Error(codes.FailedPrecondition, "managed disk must match its machine directory and agent identity")
		}
		workerCommand = "worker-agent-serve-managed"
		// Best effort: a stale seed still boots, only slower or with an older agent.
		if agent, err := bundledGuestAgent(); err != nil {
			s.events.publish("worker.seed_refresh_failed", machine.GetName(), err.Error(), timestamppb.Now())
		} else if rebuilt, err := refreshManagedAgentSeed(ctx, directory, id, machine.GetName(), agent, networkDefinition); err != nil {
			s.events.publish("worker.seed_refresh_failed", machine.GetName(), err.Error(), timestamppb.Now())
		} else if rebuilt {
			s.events.publish("worker.seed_refreshed", machine.GetName(), "", timestamppb.Now())
		}
	}
	if !managed && !s.fixtureWorkers && !protectedLegacy {
		return nil, status.Error(codes.FailedPrecondition, "disk is not Go-managed; import a copied disk explicitly")
	}
	if workerCommand == "worker-agent-bootstrap" {
		legacyMarker, markerInfo, markerErr := readRegular(filepath.Join(directory, legacyAgentMarker))
		if markerErr == nil {
			if string(legacyMarker) != id || !markerInfo.IsRegular() {
				return nil, status.Error(codes.FailedPrecondition, "legacy guest agent marker does not match the machine identity")
			}
			needsLegacyBootstrap = false
		} else if !errors.Is(markerErr, os.ErrNotExist) {
			return nil, status.Errorf(codes.FailedPrecondition, "inspect legacy guest agent marker: %v", markerErr)
		}
		bootstrapMAC, err = legacy.MachineMAC(id)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		leases, readErr := os.ReadFile("/var/db/dhcpd_leases")
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return nil, status.Errorf(codes.FailedPrecondition, "read previous DHCP leases: %v", readErr)
		}
		bootstrapBaseline = legacy.LeaseSnapshot(string(leases), machine.GetName(), bootstrapMAC)
		if needsLegacyBootstrap {
			bootstrapAgent, err = bundledGuestAgent()
			if err != nil {
				return nil, status.Error(codes.FailedPrecondition, err.Error())
			}
			bootstrapIdentity, err = hostGuestIdentity()
			if err != nil {
				return nil, status.Error(codes.FailedPrecondition, err.Error())
			}
		}
	}
	args := []string{workerCommand, disk, strconv.FormatUint(uint64(machine.GetCpus()), 10),
		strconv.FormatUint(machine.GetMemoryMib(), 10), id}
	if workerCommand == "worker-agent-bootstrap" {
		args = append(args, "--legacy-nat", bootstrapMAC.String())
	}
	if workerCommand == "worker-agent-serve-managed" && !state.Config.Rosetta {
		args = append(args, "--no-rosetta")
	}
	if workerCommand == "worker-agent-serve-managed" && !machine.GetIsolated() {
		shares, err := ReadHostShares(directory)
		if err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "cannot read host shares: %v", err)
		}
		// Phase 2 attaches every share; until then only writable /Users.
		if sharesWritableUsers(shares) {
			args = append(args, "--share-users")
		}
	}
	// A named-network VM gets its helper NIC (--network below) instead of NAT.
	if workerCommand == "worker-agent-serve-managed" && !machine.GetIsolated() && marker == nil {
		if err := checkRetiredVMNet(directory); err != nil {
			return nil, err
		}
		mac, err := worker.GuestNATMAC(id)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		args = append(args, "--nat", mac)
	}
	cmd := exec.Command(executable, args...)
	cmd.ExtraFiles = []*os.File{lease}
	if marker != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, networkFD)
		args = append(args, "--network", marker.MAC, strconv.Itoa(networkDefinition.MTU))
		cmd = exec.Command(executable, args...)
		cmd.ExtraFiles = []*os.File{lease, networkFD}
	}
	cmd.Args[0] = "machd"
	cmd.Env = environmentWith("MACH_HOME", s.root)
	cmd.Stdout, cmd.Stderr = log, log
	logx.From(ctx).Info("worker spawning", "machine", machine.GetName(), "command", workerCommand, "log_path", log.Name())
	closeWatchdog, err := attachParentWatchdog(cmd)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	s.metadataMu.RUnlock()
	metadataLocked = false
	bootRelease, _, err := s.bootGateFor(state.Config).acquire(ctx, func(position int) {
		s.events.publish("worker.queued", machine.GetName(), fmt.Sprintf("waiting for boot slot (position %d)", position), timestamppb.Now())
	})
	if err != nil {
		_ = closeWatchdog()
		if errors.Is(err, errBootGateClosed) {
			return nil, status.Error(codes.Unavailable, "controller is shutting down")
		}
		return nil, status.FromContextError(err).Err()
	}
	s.metadataMu.RLock()
	metadataLocked = true
	registry.mu.Lock()
	if ctx.Err() != nil || registry.closing {
		registry.mu.Unlock()
		bootRelease()
		return nil, status.Error(codes.Unavailable, "controller is shutting down or the request expired")
	}
	if existing := registry.byID[id]; existing != nil {
		registry.mu.Unlock()
		bootRelease()
		_ = closeWatchdog()
		return existing, nil
	}
	if err := cmd.Start(); err != nil {
		registry.mu.Unlock()
		bootRelease()
		_ = closeWatchdog()
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if networkFD != nil {
		_ = networkFD.Close()
		networkFD = nil
	}
	networkAttached = true
	worker := &managedWorker{
		process: cmd.Process, done: make(chan struct{}), readyDone: make(chan struct{}), bootRelease: bootRelease,
		logPath: log.Name(), directory: directory, machineID: id, networkClient: networkClient,
	}
	if registry.byID == nil {
		registry.byID = make(map[string]*managedWorker)
	}
	registry.byID[id] = worker
	s.events.publish("worker.started", machine.GetName(), worker.logPath, timestamppb.Now())
	registry.mu.Unlock()
	go func() {
		defer logx.Recover("worker supervisor")
		started := time.Now()
		err := cmd.Wait()
		_ = closeWatchdog()
		if cmd.ProcessState != nil {
			worker.exitCode = cmd.ProcessState.ExitCode()
			worker.agentStartupTimedOut = worker.exitCode == agentStartupTimeoutExitCode
		}
		s.finishWorker(ctx, worker, machine, err, started)
	}()
	go s.monitorWorker(worker, machine)
	if worker.networkClient != nil {
		go s.monitorNetwork(worker, machine)
	}
	if workerCommand == "worker-agent-bootstrap" && needsLegacyBootstrap {
		go s.bootstrapLegacyWorker(worker, machine, bootstrapMAC, bootstrapBaseline, bootstrapAgent, bootstrapIdentity)
	}
	return worker, nil
}

func (w *managedWorker) releaseBootSlot() {
	if w.bootRelease != nil {
		w.bootRelease()
	}
}

func (s *server) claimWorkerRetry(worker *managedWorker, ctx context.Context) bool {
	if worker == nil || ctx.Err() != nil {
		return false
	}
	r := &s.workers
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing || worker.stopping || worker.retryClaimed || r.stopRequested != nil && r.stopRequested[worker.machineID] {
		return false
	}
	worker.retryClaimed = true
	return true
}

func (s *server) clearStopRequest(id string) {
	r := &s.workers
	r.mu.Lock()
	if r.stopRequested != nil {
		delete(r.stopRequested, id)
	}
	r.mu.Unlock()
}

func (s *server) finishWorker(ctx context.Context, worker *managedWorker, machine *api.Machine, err error, started time.Time) {
	registry := &s.workers
	registry.mu.Lock()
	current := registry.byID[machine.GetId()] == worker
	if current {
		delete(registry.byID, machine.GetId())
	}
	if worker.guestConn != nil {
		_ = worker.guestConn.Close()
		worker.guestConn = nil
	}
	if worker.networkClient != nil {
		_ = worker.networkClient.Close()
		worker.networkClient = nil
	}
	if worker.escalation != nil {
		worker.escalation.Stop()
	}
	close(worker.done)
	kind, message := "worker.exited", ""
	if err != nil {
		message = fmt.Sprintf("%v. See %s", err, worker.logPath)
	}
	if worker.stopping {
		kind = "worker.stopped"
	}
	s.events.publish(kind, machine.GetName(), message, timestamppb.Now())
	closing := registry.closing
	logx.From(ctx).Info("worker exited", "machine", machine.GetName(), "exit_code", worker.exitCode, "duration_ms", logx.Ms(time.Since(started)), "unexpected", !worker.stopping && err != nil)
	registry.mu.Unlock()
	if current && !closing {
		s.removeRestoreVM(machine.GetId())
	}
	worker.releaseBootSlot()
}

func (s *server) bootstrapLegacyWorker(worker *managedWorker, machine *api.Machine, mac net.HardwareAddr, baseline legacy.LeaseBaseline, agent []byte, identity guestIdentity) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var address string
	for address == "" {
		select {
		case <-worker.done:
			return
		case <-ctx.Done():
			s.failLegacyBootstrap(worker, machine, "legacy guest did not acquire a DHCP lease")
			return
		case <-ticker.C:
			leases, err := os.ReadFile("/var/db/dhcpd_leases")
			if err != nil {
				continue
			}
			found, ok := legacy.FindLeaseAddress(string(leases), machine.GetName(), mac, baseline, uint64(time.Now().Unix()))
			if ok {
				address = found.String()
			}
		}
	}
	client, err := sshclient.New(sshclient.Config{
		StateRoot: s.root, MachineID: machine.GetId(), Host: netip.MustParseAddr(address), User: "root", ConnectTimeout: 2 * time.Second,
	})
	if err != nil {
		s.failLegacyBootstrap(worker, machine, err.Error())
		return
	}
	for {
		err = bootstrapLegacyAgent(ctx, s.root, client, machine.GetId(), agent, identity)
		if err == nil {
			break
		}
		select {
		case <-worker.done:
			return
		case <-ctx.Done():
			s.failLegacyBootstrap(worker, machine, err.Error())
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	s.events.publish("worker.bootstrap", machine.GetName(), "legacy guest agent installed over dedicated SSH", timestamppb.Now())
}

func (s *server) failLegacyBootstrap(worker *managedWorker, machine *api.Machine, message string) {
	r := &s.workers
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID[machine.GetId()] != worker || worker.stopping {
		return
	}
	worker.stopping = true
	_ = worker.stop(false)
	s.events.publish("worker.bootstrap_failed", machine.GetName(), message, timestamppb.Now())
}

func (s *server) StopMachine(ctx context.Context, req *api.StopMachineRequest) (response *api.StopMachineResponse, resultErr error) {
	started, finish := lifecycleBegin(ctx, "stop", "name", req.GetName(), "force", req.GetForce())
	defer func() { finish(resultErr) }()
	result, err := s.GetMachine(ctx, &api.GetMachineRequest{Name: req.GetName()})
	if err != nil {
		return nil, err
	}
	registry := &s.workers
	registry.mu.Lock()
	id := result.GetMachine().GetId()
	if registry.stopRequested == nil {
		registry.stopRequested = make(map[string]bool)
	}
	registry.stopRequested[id] = true
	worker := registry.byID[id]
	if worker == nil {
		registry.mu.Unlock()
		return nil, status.Error(codes.NotFound, "no controller-owned worker for this machine")
	}
	err = worker.stop(req.GetForce())
	registry.mu.Unlock()
	lifecycleStep(ctx, "stop", "signal worker", started, "machine", result.GetMachine().GetName())
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	select {
	case <-ctx.Done():
		return nil, status.Errorf(codes.DeadlineExceeded, "VM worker is still stopping: %v", ctx.Err())
	case <-worker.done:
		return &api.StopMachineResponse{Operation: &api.Operation{
			Resource: result.GetMachine().GetName(), State: "stopped",
		}}, nil
	}
}

// stop signals the worker: SIGTERM for a graceful guest shutdown, or SIGKILL
// when forced. A graceful stop also arms a one-shot escalation that kills the
// worker if it has not exited after workerStopGrace, so a worker that is wedged
// (for example while its guest is still booting) cannot stay "stopping"
// forever. The caller holds the registry lock.
func (w *managedWorker) stop(force bool) error {
	if force {
		return w.kill()
	}
	err := w.process.Signal(syscall.SIGTERM)
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	w.stopping = true
	if w.escalation == nil && w.done != nil {
		process, done := w.process, w.done
		w.escalation = time.AfterFunc(workerStopGrace, func() {
			select {
			case <-done:
			default:
				logx.From(context.Background()).Warn("worker did not stop in time; killing it", "pid", process.Pid, "grace_ms", logx.Ms(workerStopGrace))
				_ = process.Kill()
			}
		})
	}
	return nil
}

// kill ends the worker at once; its Virtualization.framework VM stops with it.
func (w *managedWorker) kill() error {
	err := w.process.Signal(syscall.SIGKILL)
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	w.stopping = true
	return nil
}

func (r *workerRegistry) close() {
	r.mu.Lock()
	r.closing = true
	active := make([]*managedWorker, 0, len(r.byID))
	for _, worker := range r.byID {
		worker.stop(false)
		active = append(active, worker)
	}
	r.mu.Unlock()
	// A worker gives the guest 30 seconds to power off and may then spend up
	// to 15 seconds in Virtualization.framework's forced-stop fallback.
	timeout, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	for _, worker := range active {
		select {
		case <-worker.done:
		case <-timeout.Done():
			worker.process.Kill()
		}
	}
	for _, worker := range active {
		<-worker.done
	}
}

func (r *workerRegistry) state(id string) string {
	state, _ := r.snapshot(id)
	return state
}

func (r *workerRegistry) snapshot(id string) (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.byID[id]
	switch {
	case w == nil:
		return "unknown", ""
	case w.stopping:
		return "stopping", w.ipAddress
	case w.ready:
		return "running", w.ipAddress
	default:
		return "starting", w.ipAddress
	}
}

func (r *workerRegistry) networkDegraded(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byID[id] != nil && r.byID[id].networkDegraded
}

// networkMonitorInterval is how often a running VM's helper connection is probed.
var networkMonitorInterval = 2 * time.Second

func (s *server) monitorNetwork(worker *managedWorker, machine *api.Machine) {
	client := worker.networkClient
	ticker := time.NewTicker(networkMonitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-worker.done:
			return
		case <-ticker.C:
			ctx, cancel := boundedNetworkContext(context.Background())
			_, err := client.Hello(ctx)
			cancel()
			if err == nil {
				continue
			}
			s.workers.mu.Lock()
			current := s.workers.byID[machine.GetId()] == worker
			if current && !worker.networkDegraded {
				worker.networkDegraded = true
				s.events.publish("network.degraded", machine.GetName(), err.Error(), timestamppb.Now())
			}
			s.workers.mu.Unlock()
			return
		}
	}
}

// setIPAddress records a late-discovered guest address for the current,
// non-stopping worker of id. It reports whether the address was recorded.
func (r *workerRegistry) setIPAddress(id string, worker *managedWorker, ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID[id] != worker || worker.stopping || !worker.ready || worker.ipAddress != "" {
		return false
	}
	worker.ipAddress = ip
	return true
}

func (s *server) workerReady(id, name string, worker *managedWorker, ipAddress string) error {
	r := &s.workers
	r.mu.Lock()
	ready := false
	if current := r.byID[id]; current == worker && !worker.stopping && !worker.ready {
		if worker.directory != "" {
			managed, err := isManagedDisk(worker.directory, id)
			if err != nil {
				s.events.publish("worker.bootstrap_failed", name, err.Error(), timestamppb.Now())
				worker.stopping = true
				if worker.process != nil {
					_ = worker.stop(false)
				} else {
					worker.releaseBootSlot()
				}
				r.mu.Unlock()
				return status.Error(codes.FailedPrecondition, err.Error())
			}
			if !managed {
				if markerErr := atomicWrite(filepath.Join(worker.directory, legacyAgentMarker), []byte(id), 0o600); markerErr != nil {
					s.events.publish("worker.bootstrap_failed", name, markerErr.Error(), timestamppb.Now())
					worker.stopping = true
					if worker.process != nil {
						_ = worker.stop(false)
					} else {
						worker.releaseBootSlot()
					}
					r.mu.Unlock()
					return status.Error(codes.FailedPrecondition, markerErr.Error())
				}
			}
		}
		worker.ipAddress = ipAddress
		worker.ready = true
		if worker.readyDone == nil {
			worker.readyDone = make(chan struct{})
		}
		worker.readyOnce.Do(func() { close(worker.readyDone) })
		s.events.publish("worker.ready", name, "", timestamppb.Now())
		ready = true
	}
	r.mu.Unlock()
	if ready {
		s.addRestoreVM(id)
		worker.releaseBootSlot()
	}
	return nil
}

func waitWorkerReady(ctx context.Context, worker *managedWorker) error {
	wait, cancel := context.WithTimeout(ctx, 3*time.Minute+15*time.Second)
	defer cancel()
	select {
	case <-wait.Done():
		return status.FromContextError(wait.Err()).Err()
	case <-worker.done:
		if worker.agentStartupTimedOut {
			return fmt.Errorf("%w: VM worker exited before becoming ready", errAgentStartupTimeout)
		}
		select {
		case <-worker.readyDone:
			return nil
		default:
			return status.Error(codes.Unavailable, "VM worker exited before becoming ready")
		}
	case <-worker.readyDone:
		return nil
	}
}

func isManagedDisk(directory, id string) (bool, error) {
	marker, _, err := readRegular(filepath.Join(directory, managedDiskMarker))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if string(marker) != id {
		return false, errors.New("managed disk marker does not match the machine identity")
	}
	return true, nil
}

func (s *server) monitorWorker(worker *managedWorker, machine *api.Machine) {
	conn, err := connectSocket(GuestSocketPath(s.root, machine.GetId()))
	if err == nil {
		defer conn.Close()
		err = s.waitForWorker(context.Background(), guest.NewGuestServiceClient(conn), worker, machine)
	}
	if err != nil {
		r := &s.workers
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.byID[machine.GetId()] == worker && !worker.stopping {
			s.events.publish("worker.unavailable", machine.GetName(), status.Convert(err).Message(), timestamppb.Now())
		}
	}
}
