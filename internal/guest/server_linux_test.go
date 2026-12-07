package guest

import (
	"context"
	"errors"
	"io"
	"net"
	"os/exec"
	"os/user"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func testAgent(t *testing.T) (context.Context, api.GuestServiceClient) {
	t.Helper()
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	listener := bufconn.Listen(1 << 20)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, listener, "fixture", current.Username) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	conn, err := grpc.NewClient("passthrough:///guest",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return ctx, api.NewGuestServiceClient(conn)
}

func TestAgentHealthAndExec(t *testing.T) {
	ctx, client := testAgent(t)
	health, err := client.Health(ctx, &api.HealthRequest{})
	if err != nil || health.GetMachineId() != "fixture" || !slices.Contains(health.GetCapabilities(), seedIdentityCapability) {
		t.Fatalf("health: %v, %v", health, err)
	}
	if _, err := client.Health(t.Context(), &api.HealthRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("health without deadline: %v", err)
	}

	stream, err := client.Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := &api.ExecStart{
		WorkingDirectory: t.TempDir(),
		Arguments:        []string{"/bin/sh", "-c", `printf '%s:%s:' "$TOKEN" "$1"; cat; printf 'err' >&2; exit 37`, "fixture", "$literal with spaces"},
		Environment:      []string{"TOKEN=value"},
	}
	if err := stream.Send(&api.ExecRequest{Payload: &api.ExecRequest_Start{Start: start}}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&api.ExecRequest{Payload: &api.ExecRequest_Stdin{Stdin: []byte("input")}}); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr string
	var exit int32 = -1
	for {
		message, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch payload := message.GetPayload().(type) {
		case *api.ExecResponse_Stdout:
			stdout += string(payload.Stdout)
		case *api.ExecResponse_Stderr:
			stderr += string(payload.Stderr)
		case *api.ExecResponse_ExitCode:
			exit = payload.ExitCode
		default:
			t.Fatalf("unexpected payload: %T", payload)
		}
	}
	if stdout != "value:$literal with spaces:input" || stderr != "err" || exit != 37 {
		t.Fatalf("exec stdout=%q stderr=%q exit=%d", stdout, stderr, exit)
	}

	terminal, err := client.Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	terminalStart := &api.ExecStart{
		Terminal: true, Rows: 24, Columns: 80,
		Arguments: []string{"/bin/sh", "-c", "stty size; read line; stty size; exit 23"},
	}
	if err := terminal.Send(&api.ExecRequest{Payload: &api.ExecRequest_Start{Start: terminalStart}}); err != nil {
		t.Fatal(err)
	}
	var transcript strings.Builder
	for !strings.Contains(transcript.String(), "24 80") {
		message, err := terminal.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if len(message.GetStdout()) == 0 {
			t.Fatalf("expected initial terminal output: %v", message)
		}
		transcript.Write(message.GetStdout())
	}
	for _, request := range []*api.ExecRequest{
		{Payload: &api.ExecRequest_Resize{Resize: &api.TerminalResize{Rows: 33, Columns: 99}}},
		{Payload: &api.ExecRequest_Stdin{Stdin: []byte("continue\n")}},
	} {
		if err := terminal.Send(request); err != nil {
			t.Fatal(err)
		}
	}
	exit = -1
	for {
		message, err := terminal.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch payload := message.GetPayload().(type) {
		case *api.ExecResponse_Stdout:
			transcript.Write(payload.Stdout)
		case *api.ExecResponse_ExitCode:
			exit = payload.ExitCode
		default:
			t.Fatalf("unexpected terminal output: %v", message)
		}
	}
	if exit != 23 || !strings.Contains(transcript.String(), "33 99") {
		t.Fatalf("terminal output %q, exit %d", transcript.String(), exit)
	}

	signaled, err := client.Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wait := &api.ExecStart{Arguments: []string{"/bin/sh", "-c", "printf ready; exec sleep 60"}}
	if err := signaled.Send(&api.ExecRequest{Payload: &api.ExecRequest_Start{Start: wait}}); err != nil {
		t.Fatal(err)
	}
	message, err := signaled.Recv()
	if err != nil || string(message.GetStdout()) != "ready" {
		t.Fatalf("command readiness: %v, %v", message, err)
	}
	if err := signaled.Send(&api.ExecRequest{Payload: &api.ExecRequest_Signal{Signal: api.ExecSignal_EXEC_SIGNAL_TERMINATE}}); err != nil {
		t.Fatal(err)
	}
	message, err = signaled.Recv()
	if err != nil || message.GetExitCode() != 143 {
		t.Fatalf("signal exit: %v, %v", message, err)
	}

	stream, err = client.Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&api.ExecRequest{Payload: &api.ExecRequest_Stdin{Stdin: []byte("invalid")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("malformed exec: %v", err)
	}
}

func TestSignalCommandReachesRetainedChild(t *testing.T) {
	// Start the child before the parent ignores TERM: dash (Debian's sh)
	// keeps a trap '' TERM ignored in subshells even after trap - TERM.
	cmd := exec.Command("/bin/sh", "-c", `sleep 60 &
child=$!
trap '' TERM
printf ready
wait "$child"
exit 47`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	finished := false
	t.Cleanup(func() {
		if !finished {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
	})
	ready := make([]byte, len("ready"))
	if _, err := io.ReadFull(stdout, ready); err != nil || string(ready) != "ready" {
		t.Fatalf("command readiness: %q, %v", ready, err)
	}
	if err := signalCommand(cmd.Process, api.ExecSignal_EXEC_SIGNAL_TERMINATE); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		finished = true
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 47 {
			t.Fatalf("shell exit after child signal: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("retained child did not receive the process-group signal")
	}
}
