package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"syscall"

	"github.com/m0tay/mach/internal/control"
	"github.com/m0tay/mach/internal/fdpass"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const transferChunk = 256 << 10

func runVMTransfer(ctx context.Context, args []string, input io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 4 || args[2] == "" || !path.IsAbs(args[3]) {
		fmt.Fprintln(stderr, "Usage: machctl vm upload|download MACHINE ABSOLUTE_GUEST_PATH")
		return exitUsage
	}
	root, err := stateRoot()
	if err != nil {
		return portalError(stderr, err)
	}
	conn, err := control.Connect(root)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUnavailable
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	start := &api.TransferStart{Machine: args[2], Path: args[3], Upload: args[1] == "upload"}
	if file := hostFileFor(start.GetUpload(), input, stdout); file != nil && fdSocketOwnedByCurrentUser(fdSocketPath(root)) {
		if token, err := fdpass.Send(fdSocketPath(root), file); err == nil {
			start.HostFdToken = token
		}
	}
	if err := transferGuestFile(ctx, api.NewMachineServiceClient(conn), start, input, stdout); err != nil {
		return portalError(stderr, err)
	}
	return 0
}

func transferGuestFile(ctx context.Context, client api.MachineServiceClient, start *api.TransferStart, input io.Reader, output io.Writer) error {
	stream, err := client.Transfer(ctx)
	if err != nil {
		return err
	}
	err = stream.Send(&api.TransferRequest{Payload: &api.TransferRequest_Start{Start: start}})
	if err == nil && start.GetUpload() && start.GetHostFdToken() == "" {
		err = sendGuestFile(stream, input)
	}
	if errors.Is(err, io.EOF) {
		_, err = stream.Recv()
		if err == nil || errors.Is(err, io.EOF) {
			return status.Error(codes.Internal, "transfer closed before all input was sent")
		}
	}
	if err != nil {
		return err
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if start.GetUpload() {
			return status.Error(codes.Internal, "unexpected upload response")
		}
		if start.GetHostFdToken() != "" {
			return status.Error(codes.Internal, "unexpected data for a host-file transfer")
		}
		data := response.GetData()
		n, err := output.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
	}
}

func hostFileFor(upload bool, input io.Reader, output io.Writer) *os.File {
	var file *os.File
	if upload {
		file, _ = input.(*os.File)
	} else {
		file, _ = output.(*os.File)
	}
	if file == nil {
		return nil
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return file
}

func fdSocketPath(root string) string {
	return filepath.Join(root, "run", "machd-fd.sock")
}

func fdSocketOwnedByCurrentUser(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func sendGuestFile(stream api.MachineService_TransferClient, input io.Reader) error {
	buffer := make([]byte, transferChunk)
	for {
		n, err := io.ReadFull(input, buffer)
		if n > 0 {
			chunk := &api.TransferRequest_Data{Data: buffer[:n]}
			if sendErr := stream.Send(&api.TransferRequest{Payload: chunk}); sendErr != nil {
				return sendErr
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
