package control

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const engineSystemMachine = "mach-system"
const engineProvisionStderrLimit = 8 << 10

func (s *server) provisionEngine(ctx context.Context) (resultErr error) {
	started := time.Now()
	logx.From(ctx).Info("engine provisioning started", "engine", "docker")
	s.events.publish("engine.provisioning", "docker", "", timestamppb.Now())
	defer func() {
		logx.From(ctx).Info("engine provisioning finished", "engine", "docker", "duration_ms", logx.Ms(time.Since(started)), "error", resultErr)
		if resultErr != nil {
			s.events.publish("engine.provision_failed", "docker", resultErr.Error(), timestamppb.Now())
			return
		}
		s.events.publish("engine.provisioned", "docker", "", timestamppb.Now())
	}()

	state, err := s.load()
	if err != nil {
		return err
	}
	machine, found := provisionEngineMachine(state.Machines)
	if !found {
		if _, err := s.createManagedMachine(ctx, engineMachineCreateRequest(), true); err != nil {
			return err
		}
		state, err = s.load()
		if err != nil {
			return err
		}
		machine, found = provisionEngineMachine(state.Machines)
		if !found {
			return status.Error(codes.Internal, "created Docker infrastructure is missing")
		}
	}

	if _, err := s.startProtectedLegacyWorker(ctx, s.snapshot(state.Config, machine)); err != nil {
		return err
	}
	client, cleanup, err := s.waitForEngineGuest(ctx)
	if err != nil {
		return err
	}
	defer cleanup()

	installCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if err := runEngineProvision(installCtx, client); err != nil {
		return err
	}
	if err := writeEngineProvision(machine.Directory, engineProvision{
		Schema: 1, MachineID: machine.ID, DockerVersion: engineDockerVersion, K3sVersion: engineK3sVersion, CreatedAt: time.Now().UTC(),
	}); err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	return nil
}

func engineMachineCreateRequest() *api.CreateMachineRequest {
	return &api.CreateMachineRequest{
		Name: engineSystemMachine, Distro: "debian", Cpus: 4, MemoryMib: 4096, DiskGib: 64, ShareUsers: true,
	}
}

// provisionEngineMachine deliberately considers only mach-system: an older
// mach-docker descriptor is handled by the existing import compatibility path.
func provisionEngineMachine(machines []legacy.Machine) (legacy.Machine, bool) {
	for _, machine := range machines {
		if strings.EqualFold(machine.Config.Name, engineSystemMachine) {
			return machine, true
		}
	}
	return legacy.Machine{}, false
}

func (s *server) waitForEngineGuest(ctx context.Context) (guest.GuestServiceClient, func() error, error) {
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for delay := 100 * time.Millisecond; ; delay = min(delay*2, 2*time.Second) {
		client, cleanup, err := s.machineGuestClient(waitCtx, engineSystemMachine)
		if err == nil {
			return client, cleanup, nil
		}
		if waitCtx.Err() != nil {
			return nil, nil, status.Errorf(codes.Unavailable, "Docker infrastructure guest agent did not become ready: %v", err)
		}
		select {
		case <-waitCtx.Done():
			return nil, nil, status.Errorf(codes.Unavailable, "Docker infrastructure guest agent did not become ready: %v", err)
		case <-time.After(delay):
		}
	}
}

func runEngineProvision(ctx context.Context, client guest.GuestServiceClient) error {
	stream, err := client.Exec(ctx)
	if err != nil {
		return err
	}
	if err := stream.Send(&guest.ExecRequest{Payload: &guest.ExecRequest_Start{Start: &guest.ExecStart{
		User: "root", Arguments: []string{"/bin/sh", "-c", engineProvisionScript()},
	}}}); err != nil {
		return err
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	var stderr []byte
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return status.Error(codes.Internal, "engine provision command ended without an exit status")
		}
		if err != nil {
			return err
		}
		switch payload := response.GetPayload().(type) {
		case *guest.ExecResponse_Stderr:
			stderr = appendEngineProvisionStderr(stderr, payload.Stderr)
		case *guest.ExecResponse_Error:
			return status.Error(codes.FailedPrecondition, payload.Error)
		case *guest.ExecResponse_ExitCode:
			return engineProvisionExitError(payload.ExitCode, string(stderr))
		}
	}
}

func appendEngineProvisionStderr(stderr, chunk []byte) []byte {
	if len(chunk) >= engineProvisionStderrLimit {
		return append(stderr[:0], chunk[len(chunk)-engineProvisionStderrLimit:]...)
	}
	stderr = append(stderr, chunk...)
	if len(stderr) > engineProvisionStderrLimit {
		copy(stderr, stderr[len(stderr)-engineProvisionStderrLimit:])
		stderr = stderr[:engineProvisionStderrLimit]
	}
	return stderr
}

func engineProvisionExitError(exitCode int32, stderr string) error {
	if exitCode == 0 {
		return nil
	}
	diagnostic := strings.TrimSpace(stderr)
	switch exitCode {
	case 20:
		return status.Error(codes.FailedPrecondition, "Docker download checksum mismatch")
	case 21:
		return status.Errorf(codes.Unavailable, "Docker install failed: %s", diagnostic)
	case 22:
		return status.Errorf(codes.Unavailable, "K3s install failed: %s", diagnostic)
	default:
		return status.Errorf(codes.Internal, "engine provision exited with status %d: %s", exitCode, diagnostic)
	}
}
