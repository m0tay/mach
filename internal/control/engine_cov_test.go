package control

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestU8DockerStateRejectsInvalidAndBrokenPolicies(t *testing.T) {
	root, _, _ := writeDockerLifecycleFixture(t)
	s := &server{root: root, dockerBackend: &u8Backend{}}
	for _, test := range []struct {
		name string
		want codes.Code
	}{
		{"unknown", codes.InvalidArgument},
		{"running-without-policy", codes.Aborted},
	} {
		t.Run(test.name, func(t *testing.T) {
			desired := "wat"
			if test.name != "unknown" {
				desired = "running"
			}
			_, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: desired})
			if status.Code(err) != test.want {
				t.Fatalf("code = %s, want %s (%v)", status.Code(err), test.want, err)
			}
		})
	}
	if err := writeDockerPolicy(root, dockerPolicy{Enabled: true, MachineID: "other", Name: "mach-system"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "running"})
	if status.Code(err) != codes.Aborted {
		t.Fatalf("changed policy code = %s, want Aborted", status.Code(err))
	}
	if err := os.WriteFile(dockerPolicyPath(root), []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "stopped"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("bad policy code = %s, want FailedPrecondition", status.Code(err))
	}
}

func TestU8DockerStateValidatesDiskAndContext(t *testing.T) {
	root, _, disk := writeDockerLifecycleFixture(t)
	s := &server{root: root, dockerBackend: &u8Backend{}}
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	if err := writeDockerPolicy(root, dockerPolicy{Enabled: true, MachineID: "docker-id", Name: "mach-system"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "running"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("missing disk code = %s, want FailedPrecondition", status.Code(err))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.SetEngineState(ctx, &api.SetEngineStateRequest{Name: "docker", DesiredState: "running"})
	if status.Code(err) != codes.Canceled {
		t.Fatalf("canceled state code = %s, want Canceled", status.Code(err))
	}
}

func TestU8DockerBackendTransitionsAndRollback(t *testing.T) {
	guestClient, closeGuest := u8GuestClient(t)
	defer closeGuest()
	oldGuest, oldDockerStart, oldDockerStop, oldK3sStart, oldK3sStop, oldPFStart, oldPFStop := dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStopDockerRelay, dockerBackendStartK3sRelay, dockerBackendStopK3sRelay, dockerBackendStartPortForward, dockerBackendStopPortForward
	t.Cleanup(func() {
		dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStopDockerRelay, dockerBackendStartK3sRelay, dockerBackendStopK3sRelay, dockerBackendStartPortForward, dockerBackendStopPortForward = oldGuest, oldDockerStart, oldDockerStop, oldK3sStart, oldK3sStop, oldPFStart, oldPFStop
	})
	var calls []string
	dockerBackendStartGuest = func(controllerDockerBackend, context.Context, *api.Machine) (guest.GuestServiceClient, func() error, error) {
		calls = append(calls, "guest")
		return guestClient, func() error { calls = append(calls, "cleanup"); return nil }, nil
	}
	dockerBackendStartDockerRelay = func(*server, context.Context, string) error { calls = append(calls, "docker-start"); return nil }
	dockerBackendStopDockerRelay = func(*server, context.Context) error { calls = append(calls, "docker-stop"); return nil }
	dockerBackendStartK3sRelay = func(*server, context.Context, *api.Machine) error { calls = append(calls, "k3s-start"); return nil }
	dockerBackendStopK3sRelay = func(*server, context.Context) error { calls = append(calls, "k3s-stop"); return nil }
	dockerBackendStartPortForward = func(*server, string) { calls = append(calls, "ports-start") }
	dockerBackendStopPortForward = func(*server) { calls = append(calls, "ports-stop") }
	b := controllerDockerBackend{server: &server{}}
	machine := &api.Machine{Id: "id", Name: "mach-system"}
	if err := b.Start(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	if err := b.Restart(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	if err := b.Stop(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	want := []string{"guest", "docker-start", "k3s-start", "ports-start", "cleanup", "guest", "ports-stop", "docker-start", "k3s-start", "ports-start", "cleanup", "ports-stop", "k3s-stop", "docker-stop"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestU8DockerBackendErrorRollbacks(t *testing.T) {
	guestClient, closeGuest := u8GuestClient(t)
	defer closeGuest()
	oldGuest, oldDockerStart, oldDockerStop, oldK3sStart, oldK3sStop, oldPFStart, oldPFStop := dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStopDockerRelay, dockerBackendStartK3sRelay, dockerBackendStopK3sRelay, dockerBackendStartPortForward, dockerBackendStopPortForward
	t.Cleanup(func() {
		dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStopDockerRelay, dockerBackendStartK3sRelay, dockerBackendStopK3sRelay, dockerBackendStartPortForward, dockerBackendStopPortForward = oldGuest, oldDockerStart, oldDockerStop, oldK3sStart, oldK3sStop, oldPFStart, oldPFStop
	})
	var calls []string
	dockerBackendStartGuest = func(controllerDockerBackend, context.Context, *api.Machine) (guest.GuestServiceClient, func() error, error) {
		return guestClient, func() error { calls = append(calls, "cleanup"); return nil }, nil
	}
	dockerBackendStartDockerRelay = func(*server, context.Context, string) error {
		calls = append(calls, "docker")
		return errors.New("docker relay")
	}
	dockerBackendStartK3sRelay = func(*server, context.Context, *api.Machine) error {
		calls = append(calls, "k3s")
		return errors.New("k3s relay")
	}
	dockerBackendStopDockerRelay = func(*server, context.Context) error { calls = append(calls, "docker-stop"); return nil }
	dockerBackendStopK3sRelay = func(*server, context.Context) error { calls = append(calls, "k3s-stop"); return errors.New("k3s stop") }
	dockerBackendStartPortForward = func(*server, string) { calls = append(calls, "ports-start") }
	dockerBackendStopPortForward = func(*server) { calls = append(calls, "ports-stop") }
	b := controllerDockerBackend{server: &server{}}
	machine := &api.Machine{Id: "id", Name: "mach-system"}
	if err := b.Start(t.Context(), machine); err == nil || !strings.Contains(err.Error(), "docker relay") || !reflect.DeepEqual(calls, []string{"docker", "cleanup"}) {
		t.Fatalf("Docker start rollback: err=%v calls=%v", err, calls)
	}
	calls = nil
	dockerBackendStartDockerRelay = func(*server, context.Context, string) error { calls = append(calls, "docker"); return nil }
	if err := b.Restart(t.Context(), machine); err == nil || !strings.Contains(err.Error(), "k3s relay") || !reflect.DeepEqual(calls, []string{"ports-stop", "docker", "k3s", "docker-stop", "cleanup"}) {
		t.Fatalf("K3s restart rollback: err=%v calls=%v", err, calls)
	}
	calls = nil
	if err := b.Stop(t.Context(), machine); err == nil || !strings.Contains(err.Error(), "k3s stop") || !reflect.DeepEqual(calls, []string{"ports-stop", "k3s-stop", "ports-start"}) {
		t.Fatalf("K3s stop rollback: err=%v calls=%v", err, calls)
	}
}

func TestU8ProvisionHelpersAndMarkerValidation(t *testing.T) {
	for _, test := range []struct {
		code int32
		want codes.Code
	}{
		{0, codes.OK}, {20, codes.FailedPrecondition}, {21, codes.Unavailable}, {22, codes.Unavailable}, {99, codes.Internal},
	} {
		if got := status.Code(engineProvisionExitError(test.code, " diagnostic ")); got != test.want {
			t.Errorf("exit %d = %s, want %s", test.code, got, test.want)
		}
	}
	if got := appendEngineProvisionStderr([]byte("1234"), []byte("5678")); string(got) != "12345678" {
		t.Fatalf("stderr = %q", got)
	}
	if got := appendEngineProvisionStderr(nil, []byte(strings.Repeat("x", engineProvisionStderrLimit+1))); len(got) != engineProvisionStderrLimit {
		t.Fatalf("stderr limit = %d", len(got))
	}
	root := t.TempDir()
	machine := dockerMachine(t, root, "mach-system", "id")
	if err := writeEngineProvision(machine.Directory, engineProvision{Schema: 1, MachineID: machine.ID}); err != nil {
		t.Fatal(err)
	}
	if err := verifyEngineProvision(machine); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machine.Directory, engineProvisionMarkerFile), []byte("{} trailing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyEngineProvision(machine); err == nil {
		t.Fatal("trailing marker data accepted")
	}
}

func TestU8EngineErrorsMapContextAndAvailability(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if status.Code(engineError(ctx, errors.New("x"))) != codes.Canceled {
		t.Fatal("canceled context was not preferred")
	}
	if status.Code(engineError(t.Context(), errors.New("x"))) != codes.FailedPrecondition {
		t.Fatal("ordinary error was not failed precondition")
	}
}

func TestU8RunEngineProvisionResponses(t *testing.T) {
	for _, test := range []struct {
		name string
		mode string
		want codes.Code
	}{
		{"success", "success", codes.OK},
		{"guest-error", "error", codes.FailedPrecondition},
		{"eof", "eof", codes.Internal},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, closeClient := u8GuestClientMode(t, test.mode)
			defer closeClient()
			if got := status.Code(runEngineProvision(t.Context(), client)); got != test.want {
				t.Fatalf("code = %s, want %s", got, test.want)
			}
		})
	}
}

type u8Backend struct{}

func (u8Backend) Start(context.Context, *api.Machine) error   { return nil }
func (u8Backend) Stop(context.Context, *api.Machine) error    { return nil }
func (u8Backend) Restart(context.Context, *api.Machine) error { return nil }

type u8ExecServer struct {
	guest.UnimplementedGuestServiceServer
	mode string
}

func (s u8ExecServer) Exec(stream grpc.BidiStreamingServer[guest.ExecRequest, guest.ExecResponse]) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	switch s.mode {
	case "error":
		return stream.Send(&guest.ExecResponse{Payload: &guest.ExecResponse_Error{Error: "guest failed"}})
	case "eof":
		return nil
	default:
		return stream.Send(&guest.ExecResponse{Payload: &guest.ExecResponse_ExitCode{ExitCode: 0}})
	}
}

func u8GuestClient(t *testing.T) (guest.GuestServiceClient, func()) {
	return u8GuestClientMode(t, "success")
}

func u8GuestClientMode(t *testing.T, mode string) (guest.GuestServiceClient, func()) {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	guest.RegisterGuestServiceServer(rpc, u8ExecServer{mode: mode})
	go rpc.Serve(listener)
	connection, err := grpc.NewClient("passthrough:///u8-guest", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		rpc.Stop()
		listener.Close()
		t.Fatal(err)
	}
	return guest.NewGuestServiceClient(connection), func() { connection.Close(); rpc.Stop(); listener.Close() }
}
