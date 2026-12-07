package control

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type p10ExecServer struct {
	guest.UnimplementedGuestServiceServer
	responses []*guest.ExecResponse
	err       error
	request   *guest.ExecRequest
}

func (s *p10ExecServer) Exec(stream grpc.BidiStreamingServer[guest.ExecRequest, guest.ExecResponse]) error {
	var err error
	s.request, err = stream.Recv()
	if err != nil {
		return err
	}
	if s.err != nil {
		return s.err
	}
	for _, response := range s.responses {
		if err := stream.Send(response); err != nil {
			return err
		}
	}
	return nil
}

func p10GuestClient(t *testing.T, server guest.GuestServiceServer) guest.GuestServiceClient {
	t.Helper()
	connListener := p10MustBufconn(t, server)
	connection, err := grpc.NewClient("passthrough:///p10-guest", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return connListener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close(); connListener.Close() })
	return guest.NewGuestServiceClient(connection)
}

func p10MustBufconn(t *testing.T, server guest.GuestServiceServer) *p10BufListener {
	t.Helper()
	l := newP10BufListener()
	rpc := grpc.NewServer()
	guest.RegisterGuestServiceServer(rpc, server)
	go rpc.Serve(l)
	t.Cleanup(rpc.Stop)
	return l
}

// p10BufListener keeps the test independent of restricted loopback sockets.
type p10BufListener struct{ *bufconn.Listener }

func newP10BufListener() *p10BufListener { return &p10BufListener{bufconn.Listen(1 << 20)} }

func TestP10DockerGuestBranches(t *testing.T) {
	for _, tc := range []struct {
		name      string
		responses []*guest.ExecResponse
		err       error
		journal   bool
		wantCode  codes.Code
		wantText  string
	}{
		{"systemctl-error", []*guest.ExecResponse{{Payload: &guest.ExecResponse_Error{Error: "bad"}}}, nil, false, codes.FailedPrecondition, ""},
		{"systemctl-diagnostic", []*guest.ExecResponse{{Payload: &guest.ExecResponse_Stderr{Stderr: []byte("  failed  ")}}, {Payload: &guest.ExecResponse_ExitCode{ExitCode: 2}}}, nil, false, codes.FailedPrecondition, "failed"},
		{"systemctl-default", []*guest.ExecResponse{{Payload: &guest.ExecResponse_ExitCode{ExitCode: 3}}}, nil, false, codes.FailedPrecondition, "systemctl exited with status 3"},
		{"journal-error", []*guest.ExecResponse{{Payload: &guest.ExecResponse_Error{Error: "bad journal"}}}, nil, true, codes.FailedPrecondition, ""},
		{"journal-output", []*guest.ExecResponse{{Payload: &guest.ExecResponse_Stdout{Stdout: []byte("log")}}, {Payload: &guest.ExecResponse_ExitCode{ExitCode: 0}}}, nil, true, codes.OK, "log"},
		{"journal-default", []*guest.ExecResponse{{Payload: &guest.ExecResponse_ExitCode{ExitCode: 4}}}, nil, true, codes.FailedPrecondition, "journalctl exited with status 4"},
		{"recv-error", nil, io.ErrUnexpectedEOF, true, codes.Unknown, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &p10ExecServer{responses: tc.responses, err: tc.err}
			client := p10GuestClient(t, server)
			if tc.journal {
				got, err := runDockerJournalctl(t.Context(), client, 4)
				if tc.wantCode == codes.OK && (err != nil || got != tc.wantText) {
					t.Fatalf("journal = %q, %v", got, err)
				}
				if tc.wantCode != codes.OK && (status.Code(err) != tc.wantCode || (tc.wantText != "" && status.Convert(err).Message() != tc.wantText)) {
					t.Fatalf("journal error = %v", err)
				}
			} else {
				err := runDockerSystemctl(t.Context(), client, "start")
				if status.Code(err) != tc.wantCode || (tc.wantText != "" && status.Convert(err).Message() != tc.wantText) {
					t.Fatalf("systemctl error = %v", err)
				}
			}
		})
	}
}

func TestP10DockerBackendLifecycleErrors(t *testing.T) {
	machine := &api.Machine{Id: "p10", Name: "mach-system"}
	srv := &server{}
	client := p10GuestClient(t, &p10ExecServer{responses: []*guest.ExecResponse{{Payload: &guest.ExecResponse_ExitCode{ExitCode: 0}}}})
	originalGuest, originalDocker, originalK3s, originalStartPort := dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStartK3sRelay, dockerBackendStartPortForward
	t.Cleanup(func() {
		dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStartK3sRelay, dockerBackendStartPortForward = originalGuest, originalDocker, originalK3s, originalStartPort
	})
	dockerBackendStartGuest = func(controllerDockerBackend, context.Context, *api.Machine) (guest.GuestServiceClient, func() error, error) {
		return client, func() error { return nil }, nil
	}
	var calls []string
	dockerBackendStartDockerRelay = func(*server, context.Context, string) error {
		calls = append(calls, "docker")
		return errors.New("docker relay")
	}
	if err := (controllerDockerBackend{server: srv}).Start(t.Context(), machine); err == nil || !strings.Contains(err.Error(), "docker relay") {
		t.Fatalf("Start error = %v", err)
	}
	dockerBackendStartDockerRelay = func(*server, context.Context, string) error { calls = append(calls, "docker"); return nil }
	dockerBackendStartK3sRelay = func(*server, context.Context, *api.Machine) error {
		calls = append(calls, "k3s")
		return errors.New("k3s relay")
	}
	if err := (controllerDockerBackend{server: srv}).Start(t.Context(), machine); err == nil || !strings.Contains(err.Error(), "k3s relay") {
		t.Fatalf("Start k3s error = %v", err)
	}
	dockerBackendStartK3sRelay = func(*server, context.Context, *api.Machine) error { calls = append(calls, "k3s"); return nil }
	dockerBackendStartPortForward = func(*server, string) { calls = append(calls, "ports") }
	if err := (controllerDockerBackend{server: srv}).Start(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 6 {
		t.Fatalf("backend calls = %v", calls)
	}
}

func TestP10DockerBackendStopRestartAndSelection(t *testing.T) {
	srv := &server{}
	if _, ok := srv.activeDockerBackend().(controllerDockerBackend); !ok {
		t.Fatal("default backend was not selected")
	}
	fake := &fakeDockerBackend{}
	srv.dockerBackend = fake
	if srv.activeDockerBackend() != fake {
		t.Fatal("configured backend was ignored")
	}
	machine := &api.Machine{Id: "p10"}
	originalGuest, originalDocker, originalK3s, originalStartPort, originalStopPort := dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStartK3sRelay, dockerBackendStartPortForward, dockerBackendStopPortForward
	t.Cleanup(func() {
		dockerBackendStartGuest, dockerBackendStartDockerRelay, dockerBackendStartK3sRelay = originalGuest, originalDocker, originalK3s
		dockerBackendStartPortForward, dockerBackendStopPortForward = originalStartPort, originalStopPort
	})
	dockerBackendStartPortForward = func(*server, string) {}
	dockerBackendStopPortForward = func(*server) {}
	dockerBackendStartGuest = func(controllerDockerBackend, context.Context, *api.Machine) (guest.GuestServiceClient, func() error, error) {
		return p10GuestClient(t, &p10ExecServer{responses: []*guest.ExecResponse{{Payload: &guest.ExecResponse_ExitCode{ExitCode: 0}}}}), func() error { return nil }, nil
	}
	dockerBackendStopK3sRelay = func(*server, context.Context) error { return errors.New("k3s stop") }
	if err := (controllerDockerBackend{server: srv}).Stop(t.Context(), machine); err == nil {
		t.Fatal("Stop accepted K3s stop failure")
	}
	dockerBackendStopK3sRelay = func(*server, context.Context) error { return nil }
	dockerBackendStopDockerRelay = func(*server, context.Context) error { return errors.New("docker stop") }
	if err := (controllerDockerBackend{server: srv}).Stop(t.Context(), machine); err == nil {
		t.Fatal("Stop accepted Docker stop failure")
	}
	dockerBackendStopDockerRelay = func(*server, context.Context) error { return nil }
	if err := (controllerDockerBackend{server: srv}).Stop(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	dockerBackendStartDockerRelay = func(*server, context.Context, string) error { return errors.New("restart docker") }
	if err := (controllerDockerBackend{server: srv}).Restart(t.Context(), machine); err == nil {
		t.Fatal("Restart accepted Docker start failure")
	}
}

func TestP10DockerMachineDiskAndRootErrors(t *testing.T) {
	if _, err := selectLegacyDockerMachine(filepath.Join(t.TempDir(), "missing"), nil); err == nil {
		t.Fatal("missing root accepted")
	}
	root := t.TempDir()
	machine := legacy.Machine{ID: "id", Directory: t.TempDir(), Config: legacy.MachineConfig{Name: "mach-system"}}
	if err := validateLegacyDockerDisk(machine); err == nil {
		t.Fatal("missing disk accepted")
	}
	path := filepath.Join(machine.Directory, "disk.raw")
	if err := os.WriteFile(path, []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateLegacyDockerDisk(machine); err == nil {
		t.Fatal("unaligned disk accepted")
	}
	if err := os.WriteFile(path, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateLegacyDockerDisk(machine); err != nil {
		t.Fatal(err)
	}
	_ = root
}

func TestP10ProxyMachineConnectionSendAndEOF(t *testing.T) {
	left, right := net.Pipe()
	t.Cleanup(func() { left.Close(); right.Close() })
	fixture := &p10ProxyFixture{responses: [][]byte{{1, 2, 3}}}
	client := p10MachineClient(t, fixture)
	done := make(chan error, 1)
	go func() { done <- proxyMachineConnection(t.Context(), client, "id", left, "tcp", "127.0.0.1:6443") }()
	if _, err := right.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 3)
	if _, err := io.ReadFull(right, buffer); err != nil {
		t.Fatal(err)
	}
	if string(buffer) != string([]byte{1, 2, 3}) {
		t.Fatalf("response = %v", buffer)
	}
	right.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type p10ProxyFixture struct {
	api.UnimplementedMachineServiceServer
	responses [][]byte
}

func (f *p10ProxyFixture) Proxy(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse]) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	for _, data := range f.responses {
		if err := stream.Send(&api.ProxyResponse{Data: data}); err != nil {
			return err
		}
	}
	return nil
}
func p10MachineClient(t *testing.T, fixture api.MachineServiceServer) api.MachineServiceClient {
	t.Helper()
	l := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	api.RegisterMachineServiceServer(rpc, fixture)
	go rpc.Serve(l)
	t.Cleanup(rpc.Stop)
	conn, err := grpc.NewClient("passthrough:///p10-machine", grpc.WithInsecure(), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return l.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); l.Close() })
	return api.NewMachineServiceClient(conn)
}
