package control

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func workerLogPrefix(id string) string {
	hash := sha256.Sum256([]byte(id))
	return fmt.Sprintf("worker-%x-", hash[:8])
}

func (s *server) StreamMachineLogs(req *api.StreamMachineLogsRequest, stream grpc.ServerStreamingServer[api.StreamMachineLogsResponse]) error {
	result, err := s.GetMachine(stream.Context(), &api.GetMachineRequest{Name: req.GetName()})
	if err != nil {
		return err
	}
	directory := filepath.Join(s.root, "run")
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return status.Error(codes.NotFound, "no worker log for this machine")
	}
	if err != nil {
		return status.Errorf(codes.Internal, "list worker logs: %v", err)
	}
	prefix := workerLogPrefix(result.GetMachine().GetId())
	for _, entry := range slices.Backward(entries) {
		name := entry.Name()
		if entry.Type().IsRegular() && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".log") {
			return streamWorkerLog(filepath.Join(directory, name), stream)
		}
	}
	return status.Error(codes.NotFound, "no worker log for this machine")
}

func streamWorkerLog(path string, stream grpc.ServerStreamingServer[api.StreamMachineLogsResponse]) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return status.Errorf(codes.Internal, "open worker log: %v", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return status.Errorf(codes.Internal, "inspect worker log: %v", err)
	}
	if !info.Mode().IsRegular() {
		return status.Error(codes.FailedPrecondition, "worker log is not a regular file")
	}
	reader := io.LimitReader(file, info.Size())
	buffer := make([]byte, 64<<10)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			if sendErr := stream.Send(&api.StreamMachineLogsResponse{Data: bytes.Clone(buffer[:n])}); sendErr != nil {
				return sendErr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return status.Errorf(codes.Internal, "read worker log: %v", err)
		}
	}
}
