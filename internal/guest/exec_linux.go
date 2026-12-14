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
	"path/filepath"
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

	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	cmd, err := a.command(ctx, start)
	if err != nil {
		return err
	}
	input, terminal, wait, err := startCommand(cmd, start, stream)
	if err != nil {
		return err
	}
	defer input.Close()
	inputResult := make(chan error, 1)
	go func() {
		if err := receiveInput(stream, input, terminal, cmd.Process); err != nil {
			inputResult <- err
			cancel()
		}
	}()

	waitErr := wait()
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

func startCommand(cmd *exec.Cmd, start *api.ExecStart, stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse]) (*os.File, bool, func() error, error) {
	if start.GetTerminal() {
		master, wait, err := startTerminal(cmd, start, execOutput{stream: stream})
		return master, true, wait, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, false, nil, status.Error(codes.Internal, err.Error())
	}
	defer read.Close()
	cmd.Stdin = read
	// gRPC permits one sender at a time. Both output pipes share this lock.
	var send sync.Mutex
	cmd.Stdout = execOutput{stream: stream, send: &send}
	cmd.Stderr = execOutput{stream: stream, send: &send, stderr: true}
	if err := cmd.Start(); err != nil {
		write.Close()
		return nil, false, nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return write, false, cmd.Wait, nil
}

func receiveInput(stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse], input *os.File, terminal bool, process *os.Process) error {
	stdinEnded := false
	endStdin := func() error {
		if stdinEnded {
			return nil
		}
		stdinEnded = true
		if terminal {
			return sendTerminalEOF(input)
		}
		input.Close()
		return nil
	}
	for {
		request, err := stream.Recv()
		if err == io.EOF {
			return endStdin()
		}
		if err != nil {
			return err
		}
		switch payload := request.GetPayload().(type) {
		case *api.ExecRequest_Stdin:
			if stdinEnded {
				return status.Error(codes.InvalidArgument, "stdin is already closed")
			}
			if len(payload.Stdin) > maxChunk {
				return status.Error(codes.InvalidArgument, "stdin chunks must be at most 64 KiB")
			}
			if _, err := input.Write(payload.Stdin); err != nil &&
				!errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.EIO) && !errors.Is(err, os.ErrClosed) {
				return status.Error(codes.Internal, err.Error())
			}
		case *api.ExecRequest_StdinEof:
			if !payload.StdinEof {
				return status.Error(codes.InvalidArgument, "stdin_eof must be true")
			}
			if err := endStdin(); err != nil {
				return err
			}
		case *api.ExecRequest_Resize:
			if !terminal || payload.Resize == nil {
				return status.Error(codes.InvalidArgument, "resize requires a terminal")
			}
			if err := resizeTerminal(input, payload.Resize.GetRows(), payload.Resize.GetColumns()); err != nil {
				return err
			}
		case *api.ExecRequest_Signal:
			if err := signalCommand(process, payload.Signal); err != nil {
				return err
			}
		default:
			return status.Error(codes.InvalidArgument, "expected stdin, terminal resize, or signal")
		}
	}
}

func signalCommand(process *os.Process, requested api.ExecSignal) error {
	var signal syscall.Signal
	switch requested {
	case api.ExecSignal_EXEC_SIGNAL_INTERRUPT:
		signal = syscall.SIGINT
	case api.ExecSignal_EXEC_SIGNAL_TERMINATE:
		signal = syscall.SIGTERM
	case api.ExecSignal_EXEC_SIGNAL_HANGUP:
		signal = syscall.SIGHUP
	case api.ExecSignal_EXEC_SIGNAL_QUIT:
		signal = syscall.SIGQUIT
	default:
		return status.Error(codes.InvalidArgument, "unsupported guest signal")
	}
	if err := syscall.Kill(-process.Pid, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
		return status.Error(codes.Internal, err.Error())
	}
	return nil
}

type execOutput struct {
	stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse]
	send   *sync.Mutex
	stderr bool
}

func (w execOutput) Write(data []byte) (int, error) {
	if w.send != nil {
		w.send.Lock()
		defer w.send.Unlock()
	}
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
	shell := loginShell(identity.Username)
	var cmd *exec.Cmd
	switch {
	case len(args) == 0:
		cmd = exec.CommandContext(ctx, shell)
		cmd.Args[0] = "-" + filepath.Base(shell)
	case args[0] == "":
		return nil, status.Error(codes.InvalidArgument, "guest executable must not be empty")
	default:
		cmd = exec.CommandContext(ctx, lookGuestPath(args[0], guestPath(identity)), args[1:]...)
	}
	cmd.SysProcAttr = process
	cmd.Dir = start.GetWorkingDirectory()
	if start.GetWorkingDirectoryOptional() {
		if info, err := os.Stat(cmd.Dir); err != nil || !info.IsDir() {
			cmd.Dir = ""
		}
	}
	if cmd.Dir == "" {
		cmd.Dir = identity.HomeDir
	}
	cmd.Env = []string{
		"HOME=" + identity.HomeDir, "USER=" + identity.Username, "LOGNAME=" + identity.Username,
		"SHELL=" + shell, "PATH=" + guestPath(identity),
	}
	for _, entry := range start.GetEnvironment() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsRune(entry, 0) {
			return nil, status.Error(codes.InvalidArgument, "environment entries must use KEY=VALUE")
		}
		if key == "TERM" {
			entry = "TERM=" + guestTerm(value, identity)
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

const fhsPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// nixosSystemPath marks a NixOS guest, whose programs live in profiles rather
// than the FHS directories.
var nixosSystemPath = "/run/current-system/sw/bin"

// guestPath is the PATH for guest commands: NixOS's default user PATH on
// NixOS guests, the FHS directories elsewhere.
func guestPath(identity *user.User) string {
	if info, err := os.Stat(nixosSystemPath); err != nil || !info.IsDir() {
		return fhsPath
	}
	return strings.Join([]string{
		"/run/wrappers/bin",
		identity.HomeDir + "/.nix-profile/bin",
		"/nix/profile/bin",
		identity.HomeDir + "/.local/state/nix/profile/bin",
		"/etc/profiles/per-user/" + identity.Username + "/bin",
		"/nix/var/nix/profiles/default/bin",
		nixosSystemPath,
		fhsPath,
	}, ":")
}

// lookGuestPath resolves a bare command name in the guest PATH (not the
// agent's own) and leaves names with a slash, or unresolved names, unchanged
// so exec reports the usual error.
func lookGuestPath(name, path string) string {
	if strings.Contains(name, "/") {
		return name
	}
	for _, directory := range filepath.SplitList(path) {
		candidate := filepath.Join(directory, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	return name
}

// fallbackTerm is used when the guest has no terminfo entry for the host's
// TERM (for example a terminal-specific name such as xterm-rex); without it,
// clear, less and editors fail with "unknown terminal type".
const fallbackTerm = "xterm-256color"

// terminfoDirectories lists where ncurses looks for entries on Debian,
// Ubuntu and NixOS guests; the per-user directories are added at lookup.
var terminfoDirectories = []string{
	"/etc/terminfo",
	"/lib/terminfo",
	"/usr/share/terminfo",
	"/usr/lib/terminfo",
	"/run/current-system/sw/share/terminfo",
	"/nix/var/nix/profiles/default/share/terminfo",
}

// guestTerm keeps term when the guest can describe it and otherwise falls
// back to xterm-256color.
func guestTerm(term string, identity *user.User) string {
	if term == "" || strings.ContainsAny(term, "/\\") || term == "." || term == ".." {
		return term
	}
	directories := append([]string{
		filepath.Join(identity.HomeDir, ".terminfo"),
		filepath.Join(identity.HomeDir, ".nix-profile/share/terminfo"),
		filepath.Join("/etc/profiles/per-user", identity.Username, "share/terminfo"),
	}, terminfoDirectories...)
	if hasTerminfo(term, directories) || !hasTerminfo(fallbackTerm, directories) {
		return term
	}
	return fallbackTerm
}

// hasTerminfo reports whether name has an entry, using both the letter and
// the hexadecimal subdirectory layouts.
func hasTerminfo(name string, directories []string) bool {
	first := name[:1]
	hex := fmt.Sprintf("%02x", name[0])
	for _, directory := range directories {
		for _, sub := range []string{first, hex} {
			if info, err := os.Stat(filepath.Join(directory, sub, name)); err == nil && !info.IsDir() {
				return true
			}
		}
	}
	return false
}

func loginShell(username string) string {
	passwd, err := os.ReadFile("/etc/passwd")
	if err == nil {
		for line := range strings.SplitSeq(string(passwd), "\n") {
			fields := strings.Split(line, ":")
			if len(fields) == 7 && fields[0] == username && filepath.IsAbs(fields[6]) {
				return fields[6]
			}
		}
	}
	return "/bin/sh"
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
