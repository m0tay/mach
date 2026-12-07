package control

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func p11NewState(t *testing.T) (*server, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "machines", "debian")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"id":"p11-id","config":{"name":"debian","distro":"debian","arch":"arm64","cpus":2,"memory_mb":1024,"disk_gb":8},"state":{"state":"Stopped"}}`
	if err := os.WriteFile(filepath.Join(dir, "machine.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("default_machine: debian\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &server{root: root}, root
}

func TestP11ServerDoctorBranches(t *testing.T) {
	previous := serverDoctorExecutable
	t.Cleanup(func() { serverDoctorExecutable = previous })
	for _, test := range []struct {
		name, output, stderr string
		exit                 bool
		code                 codes.Code
	}{
		{"valid", `{"minimum_cpus":1,"maximum_cpus":2,"minimum_memory_bytes":1,"maximum_memory_bytes":2}`, "", false, codes.OK},
		{"invalid-json", "nope", "", false, codes.Internal},
		{"invalid-limits", `{"minimum_cpus":2,"maximum_cpus":1}`, "", false, codes.Internal},
		{"stderr", "", "bad worker", true, codes.Unavailable},
		{"exit", "", "", true, codes.Unavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "probe.sh")
			script := "#!/bin/sh\n"
			if test.output != "" {
				script += "printf '%s' '" + test.output + "'\n"
			}
			if test.stderr != "" {
				script += "printf '%s' '" + test.stderr + "' >&2\n"
			}
			if test.exit {
				script += "exit 1\n"
			}
			if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			serverDoctorExecutable = func() (string, error) { return path, nil }
			s, _ := p11NewState(t)
			got, err := s.Doctor(context.Background(), &api.DoctorRequest{})
			if status.Code(err) != test.code {
				t.Fatalf("code=%v err=%v", status.Code(err), err)
			}
			if test.code == codes.OK && (got.GetMaximumCpus() != 2 || got.GetMaximumMemoryBytes() != 2) {
				t.Fatalf("response=%v", got)
			}
		})
	}
	s, _ := p11NewState(t)
	s.probeMu.Lock()
	if _, err := s.Doctor(context.Background(), &api.DoctorRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("probe lock error=%v", err)
	}
	s.probeMu.Unlock()
	serverDoctorExecutable = func() (string, error) { return "", errors.New("executable") }
	if _, err := s.Doctor(context.Background(), &api.DoctorRequest{}); status.Code(err) != codes.Internal {
		t.Fatalf("executable error=%v", err)
	}
}

func TestP11ServerLoadListGetAndMigrateErrors(t *testing.T) {
	s, root := p11NewState(t)
	if _, err := s.ListMachines(t.Context(), &api.ListMachinesRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "DEBIAN"}); err != nil {
		t.Fatal(err)
	}
	s.root = filepath.Join(root, "missing-root")
	if err := os.WriteFile(s.root, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Status(t.Context(), &api.StatusRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("status=%v", err)
	}
	if _, err := s.ListMachines(t.Context(), &api.ListMachinesRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("list=%v", err)
	}
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("get=%v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Migrate(canceled, &api.MigrateRequest{}); status.Code(err) != codes.Canceled {
		t.Fatalf("migrate=%v", err)
	}
}

func TestP11ServerServeSetupErrors(t *testing.T) {
	oldActivated, oldListen := serverActivatedListener, serverListenLocal
	t.Cleanup(func() { serverActivatedListener, serverListenLocal = oldActivated, oldListen })
	sentinel := errors.New("p11 listener")
	serverActivatedListener = func(string) (net.Listener, error) { return nil, sentinel }
	if err := serve(context.Background(), t.TempDir(), false); !errors.Is(err, sentinel) {
		t.Fatalf("activation=%v", err)
	}
	serverActivatedListener = func(string) (net.Listener, error) { return nil, nil }
	serverListenLocal = func(string) (net.Listener, error) { return nil, sentinel }
	if err := serve(context.Background(), t.TempDir(), false); !errors.Is(err, sentinel) {
		t.Fatalf("listen=%v", err)
	}
	if errorString(nil) != "clean shutdown" || errorString(sentinel) != sentinel.Error() {
		t.Fatal("errorString mismatch")
	}
	if err := Serve(context.Background(), t.TempDir()); !errors.Is(err, sentinel) {
		t.Fatalf("Serve=%v", err)
	}
	if err := ServeFixtureWorkers(context.Background(), t.TempDir()); !errors.Is(err, sentinel) {
		t.Fatalf("ServeFixtureWorkers=%v", err)
	}
}

type p11ProxyServerStream struct {
	ctx     context.Context
	recv    []*api.ProxyRequest
	sent    []*api.ProxyResponse
	recvErr error
}

func (s *p11ProxyServerStream) SetHeader(metadata.MD) error  { return nil }
func (s *p11ProxyServerStream) SendHeader(metadata.MD) error { return nil }
func (s *p11ProxyServerStream) SetTrailer(metadata.MD)       {}
func (s *p11ProxyServerStream) Context() context.Context     { return s.ctx }
func (s *p11ProxyServerStream) SendMsg(any) error            { return nil }
func (s *p11ProxyServerStream) RecvMsg(any) error            { return nil }
func (s *p11ProxyServerStream) Recv() (*api.ProxyRequest, error) {
	if len(s.recv) > 0 {
		v := s.recv[0]
		s.recv = s.recv[1:]
		return v, nil
	}
	return nil, s.recvErr
}
func (s *p11ProxyServerStream) Send(v *api.ProxyResponse) error {
	s.sent = append(s.sent, v)
	return nil
}

type p11ProxyGuestStream struct {
	recv                       []*guest.ProxyResponse
	sent                       []*guest.ProxyRequest
	sendErr, recvErr, closeErr error
}

func (s *p11ProxyGuestStream) Header() (metadata.MD, error) { return nil, nil }
func (s *p11ProxyGuestStream) Trailer() metadata.MD         { return nil }
func (s *p11ProxyGuestStream) CloseSend() error             { return s.closeErr }
func (s *p11ProxyGuestStream) Context() context.Context     { return context.Background() }
func (s *p11ProxyGuestStream) SendMsg(any) error            { return nil }
func (s *p11ProxyGuestStream) RecvMsg(any) error            { return nil }
func (s *p11ProxyGuestStream) Send(v *guest.ProxyRequest) error {
	if s.sendErr != nil {
		return s.sendErr
	}
	s.sent = append(s.sent, v)
	return nil
}
func (s *p11ProxyGuestStream) Recv() (*guest.ProxyResponse, error) {
	if len(s.recv) > 0 {
		v := s.recv[0]
		s.recv = s.recv[1:]
		return v, nil
	}
	return nil, s.recvErr
}

type p11GuestClient struct {
	target   *p11ProxyGuestStream
	proxyErr error
}

func (c p11GuestClient) Health(context.Context, *guest.HealthRequest, ...grpc.CallOption) (*guest.HealthResponse, error) {
	return nil, nil
}
func (c p11GuestClient) Exec(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[guest.ExecRequest, guest.ExecResponse], error) {
	return nil, errors.New("unused")
}
func (c p11GuestClient) Transfer(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[guest.TransferRequest, guest.TransferResponse], error) {
	return nil, errors.New("unused")
}
func (c p11GuestClient) Proxy(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[guest.ProxyRequest, guest.ProxyResponse], error) {
	return c.target, c.proxyErr
}
func (c p11GuestClient) Shutdown(context.Context, *guest.ShutdownRequest, ...grpc.CallOption) (*guest.ShutdownResponse, error) {
	return nil, nil
}

func TestP11ProxyValidationAndForwarding(t *testing.T) {
	old := proxyMachineGuestClient
	t.Cleanup(func() { proxyMachineGuestClient = old })
	for _, req := range []*api.ProxyRequest{nil, {}, {Payload: &api.ProxyRequest_Open{Open: &api.ProxyOpen{Address: "x", Network: "bad"}}}} {
		stream := &p11ProxyServerStream{ctx: context.Background(), recv: []*api.ProxyRequest{req}, recvErr: io.EOF}
		if err := (&server{}).Proxy(stream); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("req=%v err=%v", req, err)
		}
	}
	guestStream := &p11ProxyGuestStream{recv: []*guest.ProxyResponse{{Payload: &guest.ProxyResponse_Data{Data: []byte("ok")}}}, recvErr: io.EOF}
	proxyMachineGuestClient = func(*server, context.Context, string) (guest.GuestServiceClient, func() error, error) {
		return p11GuestClient{target: guestStream}, func() error { return nil }, nil
	}
	source := &p11ProxyServerStream{ctx: context.Background(), recv: []*api.ProxyRequest{{Payload: &api.ProxyRequest_Open{Open: &api.ProxyOpen{Address: "x", Network: "tcp"}}}}, recvErr: io.EOF}
	if err := (&server{}).Proxy(source); err != nil {
		t.Fatal(err)
	}
	if len(source.sent) != 1 || string(source.sent[0].GetData()) != "ok" || len(guestStream.sent) != 1 {
		t.Fatalf("source=%v target=%v", source.sent, guestStream.sent)
	}
}

func TestP11ForwardProxyInputErrors(t *testing.T) {
	for _, test := range []struct {
		name                       string
		message                    *api.ProxyRequest
		recvErr, sendErr, closeErr error
		code                       codes.Code
	}{
		{"eof", nil, io.EOF, nil, nil, codes.OK},
		{"bad payload", &api.ProxyRequest{}, nil, nil, nil, codes.InvalidArgument},
		{"send", &api.ProxyRequest{Payload: &api.ProxyRequest_Data{Data: []byte("x")}}, nil, errors.New("send"), nil, codes.Unknown},
		{"close", nil, io.EOF, nil, errors.New("close"), codes.Unknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &p11ProxyServerStream{ctx: context.Background(), recvErr: test.recvErr}
			if test.message != nil {
				s.recv = []*api.ProxyRequest{test.message}
			}
			g := &p11ProxyGuestStream{sendErr: test.sendErr, closeErr: test.closeErr}
			err := forwardProxyInput(s, g)
			if status.Code(err) != test.code {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestP11ActivatedListenerErrors(t *testing.T) {
	oldActivate, oldFree := launchActivateSocket, launchFree
	t.Cleanup(func() { launchActivateSocket, launchFree = oldActivate, oldFree })
	for _, code := range []int32{int32(syscall.ENOENT), int32(syscall.ESRCH), int32(syscall.EIO)} {
		launchActivateSocket = func(string, **int32, *uintptr) int32 { return code }
		if _, err := activatedListener(filepath.Join(t.TempDir(), "sock")); code == int32(syscall.EIO) {
			if err == nil || !strings.Contains(err.Error(), "activate launchd control socket") {
				t.Fatalf("err=%v", err)
			}
		} else if err != nil {
			t.Fatalf("code=%d err=%v", code, err)
		}
	}
	freed := false
	launchActivateSocket = func(_ string, descriptors **int32, count *uintptr) int32 {
		values := []int32{-1, -2}
		*descriptors = &values[0]
		*count = 2
		return 0
	}
	launchFree = func(unsafe.Pointer) { freed = true }
	if _, err := activatedListener(filepath.Join(t.TempDir(), "sock")); err == nil || !strings.Contains(err.Error(), "exactly one") || !freed {
		t.Fatalf("invalid activation err=%v freed=%v", err, freed)
	}
}

var _ grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse] = (*p11ProxyServerStream)(nil)
var _ grpc.BidiStreamingClient[guest.ProxyRequest, guest.ProxyResponse] = (*p11ProxyGuestStream)(nil)
