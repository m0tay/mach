package control

import (
	"context"
	"net"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func engineLogsGuestClient(t *testing.T, fixture dockerExecFixture) guest.GuestServiceClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	guest.RegisterGuestServiceServer(rpc, fixture)
	go rpc.Serve(listener)
	t.Cleanup(func() {
		rpc.Stop()
		listener.Close()
	})
	connection, err := grpc.NewClient("passthrough:///engine-logs-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return guest.NewGuestServiceClient(connection)
}

func TestEngineLogsValidateNamesAndLines(t *testing.T) {
	for _, test := range []struct {
		name  string
		lines uint32
		want  uint32
		code  codes.Code
	}{
		{"docker", 0, engineLogsDefaultLines, codes.OK},
		{"k3s", 1, 1, codes.OK},
		{"docker", engineLogsMaxLines, engineLogsMaxLines, codes.OK},
		{"docker", engineLogsMaxLines + 1, 0, codes.InvalidArgument},
		{"systemd-resolved", 1, 0, codes.InvalidArgument},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, nameErr := engineLogUnit(test.name)
			got, linesErr := validateEngineLogsLines(test.lines)
			if test.name == "systemd-resolved" {
				if status.Code(nameErr) != test.code {
					t.Fatalf("engineLogUnit(%q) = %v", test.name, nameErr)
				}
				return
			}
			if got != test.want || status.Code(linesErr) != test.code {
				t.Fatalf("validateEngineLogsLines(%d) = %d, %v", test.lines, got, linesErr)
			}
		})
	}
}

func TestRunEngineJournalctlUsesWhitelistedUnits(t *testing.T) {
	for _, test := range []struct {
		name string
		unit string
	}{
		{"docker", "docker"},
		{"k3s", "k3s"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := engineLogsGuestClient(t, dockerExecFixture{
				wantArguments: []string{"/usr/bin/journalctl", "-u", test.unit, "--no-pager", "-o", "short-iso", "-n", "37"},
				stdout:        []byte(test.name + " journal\n"),
			})
			got, err := runEngineJournalctl(t.Context(), client, test.name, test.unit, 37)
			if err != nil || got != test.name+" journal\n" {
				t.Fatalf("journal = %q, error = %v", got, err)
			}
		})
	}
}

func TestRunEngineJournalctlReturnsGuestFailure(t *testing.T) {
	client := engineLogsGuestClient(t, dockerExecFixture{wantArguments: []string{"/usr/bin/journalctl", "-u", "k3s", "--no-pager", "-o", "short-iso", "-n", "7"}, exitCode: 1})
	_, err := runEngineJournalctl(t.Context(), client, "k3s", "k3s", 7)
	if status.Code(err) != codes.FailedPrecondition || status.Convert(err).Message() != "unit failed" {
		t.Fatalf("journal failure = %v", err)
	}
}

func TestEngineLogsRequireSharedInfrastructure(t *testing.T) {
	s := &server{root: t.TempDir()}
	if _, err := s.EngineLogs(t.Context(), &api.EngineLogsRequest{Name: "k3s"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("logs without infrastructure = %v", err)
	}

	root, _, _ := writeDockerLifecycleFixture(t)
	if err := writeDockerPolicy(root, dockerPolicy{Enabled: false, MachineID: "docker-id", Name: "mach-system"}); err != nil {
		t.Fatal(err)
	}
	s = &server{root: root}
	if _, err := s.EngineLogs(t.Context(), &api.EngineLogsRequest{Name: "k3s"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("logs while disabled = %v", err)
	}
	if err := writeDockerPolicy(root, dockerPolicy{Enabled: true, MachineID: "docker-id", Name: "mach-system"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EngineLogs(t.Context(), &api.EngineLogsRequest{Name: "k3s"}); status.Code(err) != codes.Unavailable {
		t.Fatalf("logs while stopped = %v", err)
	}
}

func TestDockerLogsCompatibilityDelegatesToEngineLogs(t *testing.T) {
	s := &server{root: t.TempDir()}
	_, genericErr := s.EngineLogs(t.Context(), &api.EngineLogsRequest{Name: "docker", Lines: 17})
	_, dockerErr := s.DockerLogs(t.Context(), &api.DockerLogsRequest{Lines: 17})
	if status.Code(dockerErr) != status.Code(genericErr) || status.Convert(dockerErr).Message() != status.Convert(genericErr).Message() {
		t.Fatalf("DockerLogs = %v, EngineLogs = %v", dockerErr, genericErr)
	}
}

type engineLogsRPCFixture struct {
	api.UnimplementedEngineServiceServer
	request *api.EngineLogsRequest
}

func (f *engineLogsRPCFixture) EngineLogs(_ context.Context, request *api.EngineLogsRequest) (*api.EngineLogsResponse, error) {
	f.request = request
	return &api.EngineLogsResponse{Text: "k3s journal\n"}, nil
}

func TestEngineLogsRPC(t *testing.T) {
	listener := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	fixture := &engineLogsRPCFixture{}
	api.RegisterEngineServiceServer(rpc, fixture)
	go rpc.Serve(listener)
	defer rpc.Stop()
	defer listener.Close()
	connection, err := grpc.NewClient("passthrough:///engine-logs-rpc-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	response, err := api.NewEngineServiceClient(connection).EngineLogs(t.Context(), &api.EngineLogsRequest{Name: "k3s", Lines: 17})
	if err != nil || response.GetText() != "k3s journal\n" || fixture.request.GetName() != "k3s" || fixture.request.GetLines() != 17 {
		t.Fatalf("response = %#v, request = %#v, error = %v", response, fixture.request, err)
	}
}
