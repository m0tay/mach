package control

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/worker"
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
	if req.GetConsole() || req.GetPrevious() || req.GetFollow() {
		return s.streamConsoleLog(result.GetMachine().GetId(), req, stream)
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

// streamConsoleLog streams a machine's serial console log. The controller
// resolves the machine directory so clients never read state files directly.
func (s *server) streamConsoleLog(id string, req *api.StreamMachineLogsRequest, stream grpc.ServerStreamingServer[api.StreamMachineLogsResponse]) error {
	if req.GetPrevious() && req.GetFollow() {
		return status.Error(codes.InvalidArgument, "the previous console log cannot be followed")
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	for index := range state.Machines {
		if state.Machines[index].ID != id {
			continue
		}
		path := filepath.Join(state.Machines[index].Directory, worker.ConsoleLogName)
		if req.GetPrevious() {
			path += ".1"
		}
		return streamFile(path, "console log", req.GetFollow(), stream)
	}
	return status.Error(codes.NotFound, "machine metadata disappeared")
}

func streamWorkerLog(path string, stream grpc.ServerStreamingServer[api.StreamMachineLogsResponse]) error {
	return streamFile(path, "worker log", false, stream)
}

func streamFile(path, label string, follow bool, stream grpc.ServerStreamingServer[api.StreamMachineLogsResponse]) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return status.Errorf(codes.NotFound, "no %s for this machine", label)
	}
	if err != nil {
		return status.Errorf(codes.Internal, "open %s: %v", label, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return status.Errorf(codes.Internal, "inspect %s: %v", label, err)
	}
	if !info.Mode().IsRegular() {
		return status.Errorf(codes.FailedPrecondition, "%s is not a regular file", label)
	}
	var reader io.Reader = io.LimitReader(file, info.Size())
	if follow {
		reader = file
	}
	buffer := make([]byte, 64<<10)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			if sendErr := stream.Send(&api.StreamMachineLogsResponse{Data: bytes.Clone(buffer[:n])}); sendErr != nil {
				return sendErr
			}
		}
		if err == io.EOF && follow {
			select {
			case <-stream.Context().Done():
				return nil
			case <-time.After(250 * time.Millisecond):
			}
			continue
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return status.Errorf(codes.Internal, "read %s: %v", label, err)
		}
	}
}
