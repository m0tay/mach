package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type dockerBackend interface {
	Start(context.Context, *api.Machine) error
	Stop(context.Context, *api.Machine) error
	Restart(context.Context, *api.Machine) error
}

type controllerDockerBackend struct{ server *server }

var (
	dockerBackendStartGuest = func(b controllerDockerBackend, ctx context.Context, machine *api.Machine) (guest.GuestServiceClient, func() error, error) {
		return b.startGuest(ctx, machine)
	}
	dockerBackendStartDockerRelay = func(s *server, ctx context.Context, machineID string) error {
		return s.startManagedDockerRelay(ctx, machineID)
	}
	dockerBackendStopDockerRelay = func(s *server, ctx context.Context) error { return s.stopManagedDockerRelay(ctx) }
	dockerBackendStartK3sRelay   = func(s *server, ctx context.Context, machine *api.Machine) error {
		return s.startManagedK3sRelay(ctx, machine)
	}
	dockerBackendStopK3sRelay     = func(s *server, ctx context.Context) error { return s.stopManagedK3sRelay(ctx) }
	dockerBackendStartPortForward = func(s *server, machineID string) { s.startManagedPortForwarding(machineID) }
	dockerBackendStopPortForward  = func(s *server) { s.stopManagedPortForwarding() }
)

func (s *server) activeDockerBackend() dockerBackend {
	if s.dockerBackend != nil {
		return s.dockerBackend
	}
	return controllerDockerBackend{server: s}
}

func (b controllerDockerBackend) Start(ctx context.Context, machine *api.Machine) error {
	client, cleanup, err := dockerBackendStartGuest(b, ctx, machine)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := runDockerSystemctl(ctx, client, "start"); err != nil {
		return err
	}
	if err := dockerBackendStartDockerRelay(b.server, ctx, machine.GetId()); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = runDockerSystemctl(cleanupCtx, client, "stop")
		return err
	}
	if err := dockerBackendStartK3sRelay(b.server, ctx, machine); err != nil {
		_ = dockerBackendStopDockerRelay(b.server, context.Background())
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = runDockerSystemctl(cleanupCtx, client, "stop")
		return err
	}
	dockerBackendStartPortForward(b.server, machine.GetId())
	return nil
}

func (b controllerDockerBackend) Stop(ctx context.Context, machine *api.Machine) error {
	dockerBackendStopPortForward(b.server)
	if err := dockerBackendStopK3sRelay(b.server, ctx); err != nil {
		dockerBackendStartPortForward(b.server, machine.GetId())
		return err
	}
	if err := dockerBackendStopDockerRelay(b.server, ctx); err != nil {
		dockerBackendStartPortForward(b.server, machine.GetId())
		return err
	}
	if b.server.workers.state(machine.GetId()) == "unknown" {
		return nil
	}
	client, cleanup, err := b.server.runningMachineGuestClient(ctx, machine.GetId())
	if err != nil {
		return err
	}
	defer cleanup()
	return runDockerSystemctl(ctx, client, "stop")
}

func (b controllerDockerBackend) Restart(ctx context.Context, machine *api.Machine) error {
	client, cleanup, err := dockerBackendStartGuest(b, ctx, machine)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := runDockerSystemctl(ctx, client, "restart"); err != nil {
		return err
	}
	dockerBackendStopPortForward(b.server)
	if err := dockerBackendStartDockerRelay(b.server, ctx, machine.GetId()); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = runDockerSystemctl(cleanupCtx, client, "stop")
		return err
	}
	if err := dockerBackendStartK3sRelay(b.server, ctx, machine); err != nil {
		_ = dockerBackendStopDockerRelay(b.server, context.Background())
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = runDockerSystemctl(cleanupCtx, client, "stop")
		return err
	}
	dockerBackendStartPortForward(b.server, machine.GetId())
	return nil
}

func (b controllerDockerBackend) startGuest(ctx context.Context, machine *api.Machine) (guest.GuestServiceClient, func() error, error) {
	for attempt := 0; attempt < 2; attempt++ {
		start := b.server.startProtectedLegacyWorker
		if attempt != 0 {
			start = b.server.startProtectedLegacyWorkerRetry
		}
		worker, err := start(ctx, machine)
		if err != nil {
			return nil, nil, err
		}
		if err := waitWorkerReady(ctx, worker); err != nil {
			if attempt == 0 && errors.Is(err, errAgentStartupTimeout) && b.server.claimWorkerRetry(worker, ctx) {
				b.server.events.publish("worker.retry", machine.GetName(), "retrying after guest agent startup timeout", timestamppb.Now())
				continue
			}
			return nil, nil, err
		}
		return b.server.runningMachineGuestClient(ctx, machine.GetId())
	}
	return nil, nil, status.Error(codes.Unavailable, "infrastructure worker retry failed")
}

type managedDockerRelay struct {
	process *os.Process
	done    chan error
	logPath string
}

func (s *server) startManagedDockerRelay(ctx context.Context, machineID string) error {
	path := filepath.Join(s.root, "run", "docker.sock")
	if s.dockerRelay != nil {
		select {
		case <-s.dockerRelay.done:
			s.dockerRelay = nil
			return s.startManagedDockerRelay(ctx, machineID)
		default:
		}
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if dockerResponds(probe, path) {
			return nil
		}
		return status.Errorf(codes.Aborted, "Docker relay process is running but its socket is unavailable; see %s", s.dockerRelay.logPath)
	}
	executable, err := os.Executable()
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	log, err := os.CreateTemp(filepath.Join(s.root, "run"), "docker-relay-*.log")
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	defer log.Close()
	cmd := exec.Command(executable, "worker-docker-relay", machineID)
	cmd.Args[0] = "machd"
	cmd.Env = environmentWith("MACH_HOME", s.root)
	cmd.Stdout, cmd.Stderr = log, log
	closeWatchdog, err := attachParentWatchdog(cmd)
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	if err := cmd.Start(); err != nil {
		_ = closeWatchdog()
		return status.Error(codes.Unavailable, err.Error())
	}
	relay := &managedDockerRelay{process: cmd.Process, done: make(chan error, 1), logPath: log.Name()}
	s.dockerRelay = relay
	go func() {
		err := cmd.Wait()
		_ = closeWatchdog()
		relay.done <- err
		close(relay.done)
	}()
	readyContext, cancelReady := context.WithTimeout(ctx, 30*time.Second)
	defer cancelReady()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-relay.done:
			s.dockerRelay = nil
			return status.Errorf(codes.Unavailable, "Docker relay exited before readiness: %v. See %s", err, relay.logPath)
		case <-readyContext.Done():
			_ = s.stopManagedDockerRelay(context.Background())
			return status.FromContextError(readyContext.Err()).Err()
		case <-ticker.C:
			probe, cancel := context.WithTimeout(ctx, 2*time.Second)
			ready := dockerResponds(probe, path)
			cancel()
			if ready {
				return nil
			}
		}
	}
}

func (s *server) stopManagedDockerRelay(ctx context.Context) error {
	relay := s.dockerRelay
	if relay == nil {
		return nil
	}
	err := relay.process.Signal(syscall.SIGTERM)
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case <-relay.done:
		if s.dockerRelay == relay {
			s.dockerRelay = nil
		}
		return nil
	case <-timer.C:
		if err := relay.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("kill Docker relay: %w", err)
		}
		<-relay.done
		if s.dockerRelay == relay {
			s.dockerRelay = nil
		}
		return nil
	}
}
