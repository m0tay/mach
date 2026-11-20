package guest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (a *Agent) Exec(stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse]) error {
	select {
	case a.executions <- struct{}{}:
		defer func() { <-a.executions }()
	default:
		return status.Error(codes.ResourceExhausted, "guest command limit reached")
	}
	first, err := stream.Recv()
	if err == io.EOF {
		return status.Error(codes.InvalidArgument, "missing command start")
	}
	if err != nil {
		return err
	}
	start := first.GetStart()
	if start == nil {
		return status.Error(codes.InvalidArgument, "first request must start a command")
	}
	if start.GetTerminal() {
		return status.Error(codes.Unimplemented, "guest terminal allocation is unavailable")
	}

	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	cmd, err := a.command(ctx, start)
	if err != nil {
		return err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	defer read.Close()
	defer write.Close()
	cmd.Stdin = read

	// gRPC permits one sender at a time. Both output pipes share this lock.
	var send sync.Mutex
	cmd.Stdout = execOutput{stream: stream, send: &send}
	cmd.Stderr = execOutput{stream: stream, send: &send, stderr: true}
	if err := cmd.Start(); err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	read.Close()
	inputResult := make(chan error, 1)
	go func() {
		defer write.Close()
		if err := receiveInput(stream, write); err != nil {
			inputResult <- err
			cancel()
		}
	}()

	waitErr := cmd.Wait()
	select {
	case err := <-inputResult:
		return err
	default:
	}
	if err := stream.Context().Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	exitCode := 0
	if waitErr != nil {
		var exit *exec.ExitError
		if !errors.As(waitErr, &exit) {
			return status.Error(codes.Internal, waitErr.Error())
		}
		process := exit.ProcessState.Sys().(syscall.WaitStatus)
		exitCode = process.ExitStatus()
		if process.Signaled() {
			exitCode = 128 + int(process.Signal())
		}
	}
	return stream.Send(&api.ExecResponse{Payload: &api.ExecResponse_ExitCode{ExitCode: int32(exitCode)}})
}

func receiveInput(stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse], input *os.File) error {
	for {
		request, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		data, ok := request.GetPayload().(*api.ExecRequest_Stdin)
		if !ok || len(data.Stdin) > maxChunk {
			return status.Error(codes.InvalidArgument, "expected a stdin chunk of at most 64 KiB")
		}
		if _, err := input.Write(data.Stdin); err != nil {
			if errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrClosed) {
				return nil
			}
			return status.Error(codes.Internal, err.Error())
		}
	}
}

type execOutput struct {
	stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse]
	send   *sync.Mutex
	stderr bool
}

func (w execOutput) Write(data []byte) (int, error) {
	w.send.Lock()
	defer w.send.Unlock()
	written := 0
	for len(data) != 0 {
		n := min(len(data), maxChunk)
		chunk := bytes.Clone(data[:n])
		message := &api.ExecResponse{Payload: &api.ExecResponse_Stdout{Stdout: chunk}}
		if w.stderr {
			message.Payload = &api.ExecResponse_Stderr{Stderr: chunk}
		}
		if err := w.stream.Send(message); err != nil {
			return written, err
		}
		written += n
		data = data[n:]
	}
	return written, nil
}

func (a *Agent) command(ctx context.Context, start *api.ExecStart) (*exec.Cmd, error) {
	name := start.GetUser()
	if name == "" {
		name = a.defaultUser
	}
	identity, err := user.Lookup(name)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "guest user %q: %v", name, err)
	}
	process := &syscall.SysProcAttr{Setpgid: true}
	if os.Geteuid() == 0 {
		process.Credential, err = credentials(identity)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	} else if identity.Uid != strconv.Itoa(os.Geteuid()) || identity.Gid != strconv.Itoa(os.Getegid()) {
		return nil, status.Error(codes.PermissionDenied, "agent cannot switch guest user")
	}

	args := start.GetArguments()
	if len(args) == 0 || args[0] == "" {
		return nil, status.Error(codes.InvalidArgument, "a guest executable is required")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.SysProcAttr = process
	cmd.Dir = start.GetWorkingDirectory()
	if cmd.Dir == "" {
		cmd.Dir = identity.HomeDir
	}
	cmd.Env = []string{
		"HOME=" + identity.HomeDir, "USER=" + identity.Username, "LOGNAME=" + identity.Username,
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	for _, entry := range start.GetEnvironment() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsRune(entry, 0) {
			return nil, status.Error(codes.InvalidArgument, "environment entries must use KEY=VALUE")
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

func credentials(identity *user.User) (*syscall.Credential, error) {
	uid, err := strconv.ParseUint(identity.Uid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("invalid guest UID: %w", err)
	}
	gid, err := strconv.ParseUint(identity.Gid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("invalid guest GID: %w", err)
	}
	groupIDs, err := identity.GroupIds()
	if err != nil {
		return nil, fmt.Errorf("read guest supplementary groups: %w", err)
	}
	groups := make([]uint32, 0, len(groupIDs))
	for _, id := range groupIDs {
		group, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid guest supplementary GID: %w", err)
		}
		groups = append(groups, uint32(group))
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}, nil
}
