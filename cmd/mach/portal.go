package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"golang.org/x/term"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const portalChunk = 64 << 10

func parsePortal(args []string, cwd string, lookup func(string) (string, bool)) (*api.ExecStart, error) {
	start := &api.ExecStart{}
	if cwd == "/Users" || strings.HasPrefix(cwd, "/Users/") {
		start.WorkingDirectory = cwd
	}
	for len(args) != 0 {
		option := args[0]
		if option == "--" {
			start.Arguments = args[1:]
			return start, nil
		}
		if !strings.HasPrefix(option, "-") || option == "-" {
			start.Arguments = args
			return start, nil
		}
		switch option {
		case "-m", "-u", "-C", "-e":
			if len(args) < 2 || args[1] == "" {
				return nil, fmt.Errorf("%s requires a value", option)
			}
		default:
			return nil, fmt.Errorf("unknown option %s. Use -- before a guest command beginning with a dash", option)
		}
		value := args[1]
		switch option {
		case "-m":
			start.Machine = value
		case "-u":
			start.User = value
		case "-C":
			start.WorkingDirectory = value
		case "-e":
			key, _, assigned := strings.Cut(value, "=")
			if key == "" {
				return nil, errors.New("-e requires a nonempty environment variable name")
			}
			if !assigned {
				inherited, ok := lookup(key)
				if !ok {
					return nil, fmt.Errorf("environment variable %s is unset", key)
				}
				value = key + "=" + inherited
			}
			start.Environment = append(start.Environment, value)
		}
		args = args[2:]
	}
	return start, nil
}

func runPortal(ctx context.Context, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	start, err := parsePortal(args, cwd, os.LookupEnv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	return streamPortal(ctx, start, stdin, stdout, stderr)
}

func streamPortal(ctx context.Context, start *api.ExecStart, stdin *os.File, stdout, stderr io.Writer) int {
	root, err := stateRoot()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	conn, err := control.Connect(root)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUnavailable
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := api.NewMachineServiceClient(conn).Exec(ctx)
	if err != nil {
		return portalError(stderr, err)
	}

	signals := make(chan os.Signal, 8)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGWINCH)
	defer signal.Stop(signals)
	fd := int(stdin.Fd())
	output, outputIsFile := stdout.(*os.File)
	if term.IsTerminal(fd) && outputIsFile && term.IsTerminal(int(output.Fd())) {
		columns, rows, err := term.GetSize(fd)
		if err != nil {
			return portalError(stderr, err)
		}
		previous, err := term.MakeRaw(fd)
		if err != nil {
			return portalError(stderr, err)
		}
		defer term.Restore(fd, previous)
		start.Terminal, start.Rows, start.Columns = true, uint32(rows), uint32(columns)
		if value, ok := os.LookupEnv("TERM"); ok {
			start.Environment = append([]string{"TERM=" + value}, start.Environment...)
		}
	}
	if err := stream.Send(&api.ExecRequest{Payload: &api.ExecRequest_Start{Start: start}}); err != nil && !errors.Is(err, io.EOF) {
		return portalError(stderr, err)
	}

	var sender sync.Mutex
	send := func(request *api.ExecRequest) error {
		sender.Lock()
		defer sender.Unlock()
		return stream.Send(request)
	}
	inputError := make(chan error, 1)
	go func() {
		if err := streamPortalInput(stdin, send); err != nil && !errors.Is(err, io.EOF) {
			inputError <- err
			cancel()
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case sig := <-signals:
				request := portalSignal(sig, start.Terminal, fd)
				if request != nil && send(request) != nil {
					return
				}
			}
		}
	}()
	for {
		message, err := stream.Recv()
		if err != nil {
			select {
			case inputErr := <-inputError:
				return portalError(stderr, inputErr)
			default:
			}
			if errors.Is(err, io.EOF) {
				err = errors.New("guest stream ended without an exit status")
			}
			return portalError(stderr, err)
		}
		switch payload := message.GetPayload().(type) {
		case *api.ExecResponse_Stdout:
			if _, err := stdout.Write(payload.Stdout); err != nil {
				return portalError(stderr, err)
			}
		case *api.ExecResponse_Stderr:
			if _, err := stderr.Write(payload.Stderr); err != nil {
				return portalError(stderr, err)
			}
		case *api.ExecResponse_ExitCode:
			if payload.ExitCode < 0 || payload.ExitCode > 255 {
				return portalError(stderr, errors.New("guest returned an invalid exit status"))
			}
			if start.GetEphemeralDistro() != "" {
				if _, err := stream.Recv(); err != io.EOF {
					if err == nil {
						err = errors.New("guest sent output after its exit status")
					}
					return portalError(stderr, err)
				}
			}
			return int(payload.ExitCode)
		case *api.ExecResponse_Error:
			return portalError(stderr, errors.New(payload.Error))
		default:
			return portalError(stderr, errors.New("guest returned an unknown exec response"))
		}
	}
}

func streamPortalInput(input io.Reader, send func(*api.ExecRequest) error) error {
	buffer := make([]byte, portalChunk)
	for {
		n, err := input.Read(buffer)
		if n > 0 {
			chunk := append([]byte(nil), buffer[:n]...)
			if err := send(&api.ExecRequest{Payload: &api.ExecRequest_Stdin{Stdin: chunk}}); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return send(&api.ExecRequest{Payload: &api.ExecRequest_StdinEof{StdinEof: true}})
		}
		if err != nil {
			return err
		}
	}
}

func portalSignal(sig os.Signal, terminal bool, fd int) *api.ExecRequest {
	var named api.ExecSignal
	switch sig {
	case syscall.SIGINT:
		named = api.ExecSignal_EXEC_SIGNAL_INTERRUPT
	case syscall.SIGTERM:
		named = api.ExecSignal_EXEC_SIGNAL_TERMINATE
	case syscall.SIGHUP:
		named = api.ExecSignal_EXEC_SIGNAL_HANGUP
	case syscall.SIGQUIT:
		named = api.ExecSignal_EXEC_SIGNAL_QUIT
	case syscall.SIGWINCH:
		if terminal {
			columns, rows, err := term.GetSize(fd)
			if err == nil && rows > 0 && columns > 0 {
				return &api.ExecRequest{Payload: &api.ExecRequest_Resize{
					Resize: &api.TerminalResize{Rows: uint32(rows), Columns: uint32(columns)},
				}}
			}
		}
		return nil
	default:
		return nil
	}
	return &api.ExecRequest{Payload: &api.ExecRequest_Signal{Signal: named}}
}

func portalError(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, status.Convert(err).Message())
	switch status.Code(err) {
	case codes.NotFound:
		return exitNotFound
	case codes.InvalidArgument:
		return exitUsage
	case codes.Unavailable, codes.Unimplemented, codes.DeadlineExceeded:
		return exitUnavailable
	default:
		return exitFailure
	}
}
