package control

import (
	"context"
	"net"
	"reflect"
	"testing"

	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

type dockerExecFixture struct {
	guest.UnimplementedGuestServiceServer
	wantAction    string
	wantArguments []string
	stdout        []byte
	exitCode      int32
}

func (f dockerExecFixture) Exec(stream grpc.BidiStreamingServer[guest.ExecRequest, guest.ExecResponse]) error {
	request, err := stream.Recv()
	if err != nil {
		return err
	}
	want := f.wantArguments
	if len(want) == 0 {
		want = []string{"/usr/bin/systemctl", f.wantAction, "docker.service"}
	}
	if request.GetStart().GetUser() != "root" || !reflect.DeepEqual(request.GetStart().GetArguments(), want) {
		return stream.Send(&guest.ExecResponse{Payload: &guest.ExecResponse_Error{Error: "unexpected command"}})
	}
	if len(f.stdout) != 0 {
		if err := stream.Send(&guest.ExecResponse{Payload: &guest.ExecResponse_Stdout{Stdout: f.stdout}}); err != nil {
			return err
		}
	}
	if f.exitCode != 0 {
		if err := stream.Send(&guest.ExecResponse{Payload: &guest.ExecResponse_Stderr{Stderr: []byte("unit failed")}}); err != nil {
			return err
		}
	}
	return stream.Send(&guest.ExecResponse{Payload: &guest.ExecResponse_ExitCode{ExitCode: f.exitCode}})
}

func TestRunDockerJournalctlUsesFixedRootCommand(t *testing.T) {
	listener := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	guest.RegisterGuestServiceServer(rpc, dockerExecFixture{
		wantArguments: []string{"/usr/bin/journalctl", "-u", "docker", "--no-pager", "-o", "short-iso", "-n", "37"},
		stdout:        []byte("2026-12-05T12:00:00+00:00 dockerd started\n"),
	})
	go rpc.Serve(listener)
	defer rpc.Stop()
	connection, err := grpc.NewClient("passthrough:///docker-guest-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	got, err := runDockerJournalctl(t.Context(), guest.NewGuestServiceClient(connection), 37)
	if err != nil || got != "2026-12-05T12:00:00+00:00 dockerd started\n" {
		t.Fatalf("journal = %q, error = %v", got, err)
	}
}

func TestRunDockerSystemctlUsesFixedRootCommand(t *testing.T) {
	for _, test := range []struct {
		action   string
		exitCode int32
		wantErr  bool
	}{{"start", 0, false}, {"stop", 1, true}, {"restart", 0, false}} {
		t.Run(test.action, func(t *testing.T) {
			listener := bufconn.Listen(1 << 20)
			rpc := grpc.NewServer()
			guest.RegisterGuestServiceServer(rpc, dockerExecFixture{wantAction: test.action, exitCode: test.exitCode})
			go rpc.Serve(listener)
			defer rpc.Stop()
			connection, err := grpc.NewClient("passthrough:///docker-guest-test",
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			err = runDockerSystemctl(t.Context(), guest.NewGuestServiceClient(connection), test.action)
			if (err != nil) != test.wantErr {
				t.Fatalf("error = %v", err)
			}
		})
	}
	if err := runDockerSystemctl(t.Context(), nil, "enable"); err == nil {
		t.Fatal("unsupported action was accepted")
	}
}
