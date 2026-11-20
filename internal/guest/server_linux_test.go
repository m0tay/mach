package guest

import (
	"context"
	"errors"
	"io"
	"net"
	"os/user"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestAgentHealthAndExec(t *testing.T) {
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
		listener.Close()
		if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) {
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
	defer conn.Close()
	client := api.NewGuestServiceClient(conn)
	health, err := client.Health(ctx, &api.HealthRequest{})
	if err != nil || health.GetMachineId() != "fixture" {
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
