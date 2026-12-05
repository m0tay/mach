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
	dockerLogsDefaultLines = 200
	dockerLogsMaxLines     = 10000
)

func validateDockerLogsLines(lines uint32) (uint32, error) {
	if lines == 0 {
		return dockerLogsDefaultLines, nil
	}
	if lines > dockerLogsMaxLines {
		return 0, status.Errorf(codes.InvalidArgument, "Docker log lines must be between 1 and %d", dockerLogsMaxLines)
	}
	return lines, nil
}

func runDockerSystemctl(ctx context.Context, client guest.GuestServiceClient, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return status.Error(codes.InvalidArgument, "unsupported Docker service action")
	}
	stream, err := client.Exec(ctx)
	if err != nil {
		return err
	}
	request := &guest.ExecRequest{Payload: &guest.ExecRequest_Start{Start: &guest.ExecStart{
		User: "root", Arguments: []string{"/usr/bin/systemctl", action, "docker.service"},
	}}}
	if err := stream.Send(request); err != nil {
		return err
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	var diagnostic strings.Builder
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return status.Error(codes.Internal, "Docker service command ended without an exit status")
		}
		if err != nil {
			return err
		}
		switch payload := response.GetPayload().(type) {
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
			return status.Error(codes.FailedPrecondition, payload.Error)
		case *guest.ExecResponse_ExitCode:
			if payload.ExitCode == 0 {
				return nil
			}
			message := strings.TrimSpace(diagnostic.String())
			if message == "" {
				message = fmt.Sprintf("systemctl exited with status %d", payload.ExitCode)
			}
			return status.Error(codes.FailedPrecondition, message)
		}
	}
}

func (s *server) DockerLogs(ctx context.Context, req *api.DockerLogsRequest) (*api.DockerLogsResponse, error) {
	lines, err := validateDockerLogsLines(req.GetLines())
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
	text, err := runDockerJournalctl(ctx, client, lines)
	if err != nil {
		return nil, err
	}
	return &api.DockerLogsResponse{Text: text}, nil
}

func runDockerJournalctl(ctx context.Context, client guest.GuestServiceClient, lines uint32) (string, error) {
	stream, err := client.Exec(ctx)
	if err != nil {
		return "", err
	}
	request := &guest.ExecRequest{Payload: &guest.ExecRequest_Start{Start: &guest.ExecStart{
		User: "root", Arguments: []string{"/usr/bin/journalctl", "-u", "docker", "--no-pager", "-o", "short-iso", "-n", strconv.FormatUint(uint64(lines), 10)},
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
			return "", status.Error(codes.Internal, "Docker journal command ended without an exit status")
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
