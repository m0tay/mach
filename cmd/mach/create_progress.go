package main

import (
	"context"
	"fmt"
	"io"
	"os"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func createMachineWithProgress(ctx context.Context, client api.MachineServiceClient, request *api.CreateMachineRequest, stderr io.Writer) (*api.CreateMachineResponse, error) {
	stream, err := client.CreateMachineWithProgress(ctx, &api.CreateMachineWithProgressRequest{Request: request})
	if status.Code(err) == codes.Unimplemented {
		return client.CreateMachine(ctx, request)
	}
	if err != nil {
		return nil, err
	}
	terminal := outputIsTerminal(stderr) && os.Getenv("TERM") != "dumb"
	lineOpen := false
	defer func() {
		if lineOpen {
			fmt.Fprintln(stderr)
		}
	}()
	seen := false
	var lastPhase api.CreateMachinePhase
	for {
		message, err := stream.Recv()
		if err != nil {
			if !seen && status.Code(err) == codes.Unimplemented {
				return client.CreateMachine(ctx, request)
			}
			if err == io.EOF {
				return nil, status.Error(codes.Internal, "create progress stream ended without a result")
			}
			return nil, err
		}
		seen = true
		if result := message.GetResult(); result != nil {
			return result, nil
		}
		if progress := message.GetProgress(); progress != nil {
			label := createProgressLabel(progress.GetPhase())
			if label == "" {
				continue
			}
			if terminal {
				if progress.GetBytesDownloaded() != 0 && progress.GetPhase() == api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING {
					label = fmt.Sprintf("%s: %s (%s/s)", label, humanBytes(progress.GetBytesDownloaded()), humanBytes(progress.GetBytesPerSecond()))
				}
				fmt.Fprintf(stderr, "\r\x1b[2K%s", label)
				lineOpen = true
			} else if progress.GetPhase() != lastPhase {
				fmt.Fprintln(stderr, label)
			}
			lastPhase = progress.GetPhase()
		}
	}
}

func createProgressLabel(phase api.CreateMachinePhase) string {
	switch phase {
	case api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING:
		return "Downloading image"
	case api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING:
		return "Verifying image"
	case api.CreateMachinePhase_CREATE_MACHINE_PHASE_EXTRACTING:
		return "Extracting image"
	case api.CreateMachinePhase_CREATE_MACHINE_PHASE_CONVERTING:
		return "Converting image"
	case api.CreateMachinePhase_CREATE_MACHINE_PHASE_PREPARING_DISK:
		return "Preparing disk"
	default:
		return ""
	}
}
