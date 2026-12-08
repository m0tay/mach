package control

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	engineLogsDefaultLines = 200
	engineLogsMaxLines     = 10000
)

func validateEngineLogsLines(lines uint32) (uint32, error) {
	if lines == 0 {
		return engineLogsDefaultLines, nil
	}
	if lines > engineLogsMaxLines {
		return 0, status.Errorf(codes.InvalidArgument, "engine log lines must be between 1 and %d", engineLogsMaxLines)
	}
	return lines, nil
}

func engineLogUnit(name string) (string, error) {
	switch name {
	case "docker", "k3s":
		return name, nil
	default:
		return "", status.Error(codes.InvalidArgument, "engine logs are available only for docker or k3s")
	}
}

// EngineLogs returns journal output only for services owned by Mach's shared
// infrastructure VM. The name-to-unit mapping is deliberately closed.
func (s *server) EngineLogs(ctx context.Context, req *api.EngineLogsRequest) (*api.EngineLogsResponse, error) {
	unit, err := engineLogUnit(req.GetName())
	if err != nil {
		return nil, err
	}
	lines, err := validateEngineLogsLines(req.GetLines())
	if err != nil {
		return nil, err
	}
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	descriptor, err := selectLegacyDockerMachine(s.root, state.Machines)
	if errors.Is(err, os.ErrNotExist) {
		return nil, status.Error(codes.FailedPrecondition, "Docker compatibility is not imported; run machctl docker import")
	}
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	policy, present, err := readDockerPolicy(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if !present || !policy.Enabled {
		return nil, status.Error(codes.FailedPrecondition, "Docker compatibility is not enabled; run machctl docker enable")
	}
	if policy.MachineID != descriptor.ID || policy.Name != descriptor.Config.Name {
		return nil, status.Error(codes.FailedPrecondition, "Docker compatibility infrastructure changed after opt-in")
	}
	if s.workers.state(descriptor.ID) != "running" {
		return nil, status.Error(codes.Unavailable, "Docker infrastructure VM is not running")
	}
	client, cleanup, err := s.runningMachineGuestClient(ctx, descriptor.ID)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	text, err := runEngineJournalctl(ctx, client, req.GetName(), unit, lines)
	if err != nil {
		return nil, err
	}
	return &api.EngineLogsResponse{Text: text}, nil
}

func runEngineJournalctl(ctx context.Context, client guest.GuestServiceClient, name, unit string, lines uint32) (string, error) {
	stream, err := client.Exec(ctx)
	if err != nil {
		return "", err
	}
	request := &guest.ExecRequest{Payload: &guest.ExecRequest_Start{Start: &guest.ExecStart{
		User: "root", Arguments: []string{"/usr/bin/journalctl", "-u", unit, "--no-pager", "-o", "short-iso", "-n", strconv.FormatUint(uint64(lines), 10)},
	}}}
	if err := stream.Send(request); err != nil {
		return "", err
	}
	if err := stream.CloseSend(); err != nil {
		return "", err
	}
	var output, diagnostic bytes.Buffer
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return "", status.Errorf(codes.Internal, "%s journal command ended without an exit status", strings.ToUpper(name[:1])+name[1:])
		}
		if err != nil {
			return "", err
		}
		switch payload := response.GetPayload().(type) {
		case *guest.ExecResponse_Stdout:
			output.Write(payload.Stdout)
		case *guest.ExecResponse_Stderr:
			remaining := 4096 - diagnostic.Len()
			if remaining > 0 {
				chunk := payload.Stderr
				if len(chunk) > remaining {
					chunk = chunk[:remaining]
				}
				diagnostic.Write(chunk)
			}
		case *guest.ExecResponse_Error:
			return "", status.Error(codes.FailedPrecondition, payload.Error)
		case *guest.ExecResponse_ExitCode:
			if payload.ExitCode == 0 {
				return output.String(), nil
			}
			message := strings.TrimSpace(diagnostic.String())
			if message == "" {
				message = fmt.Sprintf("journalctl exited with status %d", payload.ExitCode)
			}
			return "", status.Error(codes.FailedPrecondition, message)
		}
	}
}
