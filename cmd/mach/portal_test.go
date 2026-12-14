package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/m0tay/mach/internal/control"
	controlapi "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPortalOptions(t *testing.T) {
	lookup := func(name string) (string, bool) { return "inherited", name == "TOKEN" }
	start, err := parsePortal([]string{"-m", "vm", "-u", "root", "-e", "TOKEN", "-e", "EMPTY=", "start", "--help"}, "/Users/test", lookup)
	if err != nil || start.GetMachine() != "vm" || start.GetUser() != "root" ||
		start.GetWorkingDirectory() != "/Users/test" || !start.GetWorkingDirectoryOptional() ||
		!slices.Equal(start.GetEnvironment(), []string{"TOKEN=inherited", "EMPTY="}) ||
		!slices.Equal(start.GetArguments(), []string{"start", "--help"}) {
		t.Fatalf("parse portal prefix: %v, %v", start, err)
	}
	start, err = parsePortal([]string{"-C", "/tmp", "--", "-guest"}, "/Users/test", lookup)
	if err != nil || start.GetWorkingDirectory() != "/tmp" || start.GetWorkingDirectoryOptional() || !slices.Equal(start.GetArguments(), []string{"-guest"}) {
		t.Fatalf("parse portal delimiter: %v, %v", start, err)
	}
	if _, err := parsePortal([]string{"-e", "MISSING"}, "", lookup); err == nil {
		t.Fatal("missing inherited environment variable should fail")
	}
	for _, command := range []string{"docker", "list", "start", "stop"} {
		parsed, err := parsePortal([]string{command, "--help"}, "/Users/test", lookup)
		if err != nil || !slices.Equal(parsed.GetArguments(), []string{command, "--help"}) {
			t.Errorf("guest command %q changed: %v, %v", command, parsed, err)
		}
	}
}

func TestPortalSignalMappingAndTerminalResize(t *testing.T) {
	for signal, expected := range map[os.Signal]controlapi.ExecSignal{
		syscall.SIGINT:  controlapi.ExecSignal_EXEC_SIGNAL_INTERRUPT,
		syscall.SIGTERM: controlapi.ExecSignal_EXEC_SIGNAL_TERMINATE,
		syscall.SIGHUP:  controlapi.ExecSignal_EXEC_SIGNAL_HANGUP,
		syscall.SIGQUIT: controlapi.ExecSignal_EXEC_SIGNAL_QUIT,
	} {
		request := portalSignal(signal, false, -1)
		if request.GetSignal() != expected {
			t.Errorf("signal %v mapped to %v, want %v", signal, request.GetSignal(), expected)
		}
	}
	if request := portalSignal(syscall.SIGWINCH, false, -1); request != nil {
		t.Fatalf("non-terminal resize produced request: %v", request)
	}

	terminal, peer, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	defer peer.Close()
	if err := pty.Setsize(terminal, &pty.Winsize{Rows: 37, Cols: 113}); err != nil {
		t.Fatal(err)
	}
	request := portalSignal(syscall.SIGWINCH, true, int(terminal.Fd()))
	resize := request.GetResize()
	if resize.GetRows() != 37 || resize.GetColumns() != 113 {
		t.Fatalf("terminal resize: %v", resize)
	}
}

type fixtureExecServer struct {
	api.UnimplementedGuestServiceServer
	machineID string
}

func (f fixtureExecServer) Health(context.Context, *api.HealthRequest) (*api.HealthResponse, error) {
	return &api.HealthResponse{MachineId: f.machineID}, nil
}

func (fixtureExecServer) Exec(stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse]) error {
	request, err := stream.Recv()
	if err != nil {
		return err
	}
	if !slices.Equal(request.GetStart().GetArguments(), []string{"start", "$literal"}) {
		return errors.New("guest command changed")
	}
	var input []byte
	for {
		request, err := stream.Recv()
		if err != nil {
			return err
		}
		if request.GetStdinEof() {
			break
		}
		input = append(input, request.GetStdin()...)
	}
	for _, message := range []*api.ExecResponse{
		{Payload: &api.ExecResponse_Stdout{Stdout: input}},
		{Payload: &api.ExecResponse_Stderr{Stderr: []byte("diagnostic")}},
		{Payload: &api.ExecResponse_ExitCode{ExitCode: 255}},
	} {
		if err := stream.Send(message); err != nil {
			return err
		}
	}
	return nil
}

func (fixtureExecServer) Transfer(stream grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	header := first.GetHeader()
	if header.GetPath() != "/tmp/fixture" {
		return status.Error(codes.InvalidArgument, "unexpected guest transfer request")
	}
	if header.GetUpload() {
		data, err := stream.Recv()
		if err != nil || string(data.GetData()) != "upload bytes" {
			return status.Error(codes.InvalidArgument, "unexpected upload bytes")
		}
		if _, err := stream.Recv(); err != io.EOF {
			return status.Error(codes.InvalidArgument, "expected end of upload")
		}
		return nil
	}
	return stream.Send(&api.TransferResponse{Payload: &api.TransferResponse_Data{Data: []byte("fixture bytes")}})
}

func (fixtureExecServer) Proxy(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if endpoint := first.GetOpen(); endpoint.GetNetwork() != "unix" || endpoint.GetAddress() != "/tmp/echo.sock" {
		return status.Error(codes.InvalidArgument, "unexpected guest relay endpoint")
	}
	data, err := stream.Recv()
	if err != nil {
		return err
	}
	if _, err := stream.Recv(); err != io.EOF {
		return status.Error(codes.InvalidArgument, "guest did not receive a half-close")
	}
	return stream.Send(&api.ProxyResponse{Payload: &api.ProxyResponse_Data{Data: data.GetData()}})
}

func TestPortalStreamsExactExit(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "mach-portal-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("MACH_HOME", root)
	fixture := filepath.Join("..", "..", "tests", "fixtures", "rust-v0.15.0")
	for target, name := range map[string]string{
		"config.yaml":                         "config.yaml",
		"machines/baseline-user/machine.yaml": "machine.yaml",
	} {
		destination := filepath.Join(root, target)
		data, err := os.ReadFile(filepath.Join(fixture, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const id = "0d845319-07d3-4c91-b9d8-b185b5ca82fd"
	listener, err := control.ListenGuest(root, id)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server := grpc.NewServer()
	api.RegisterGuestServiceServer(server, fixtureExecServer{machineID: id})
	go server.Serve(listener)
	defer server.Stop()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- control.Serve(ctx, root) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("controller: %v", err)
		}
	}()
	for {
		if info, err := os.Stat(control.SocketPath(root)); err == nil && info.Mode().Perm() == 0o600 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("controller socket did not become ready")
		case <-time.After(5 * time.Millisecond):
		}
	}

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if _, err := write.WriteString("input"); err != nil {
		write.Close()
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runPortal(ctx, []string{"start", "$literal"}, read, &stdout, &stderr)
	if code != 255 || stdout.String() != "input" || stderr.String() != "diagnostic" {
		t.Fatalf("portal stdout=%q stderr=%q exit=%d", stdout.String(), stderr.String(), code)
	}

	stderr.Reset()
	stdout.Reset()
	code = run(ctx, "machctl", []string{"vm", "download", "baseline-user", "/tmp/fixture"}, &stdout, &stderr)
	if code != 0 || stdout.String() != "fixture bytes" || stderr.Len() != 0 {
		t.Fatalf("download stdout=%q stderr=%q exit=%d", stdout.String(), stderr.String(), code)
	}
	stdout.Reset()
	code = runVMTransfer(ctx, []string{"vm", "upload", "baseline-user", "/tmp/fixture"}, strings.NewReader("upload bytes"), &stdout, &stderr)
	if code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("upload stdout=%q stderr=%q exit=%d", stdout.String(), stderr.String(), code)
	}

	conn, err := control.Connect(root)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	relay, err := controlapi.NewMachineServiceClient(conn).Proxy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []*controlapi.ProxyRequest{
		{Payload: &controlapi.ProxyRequest_Open{Open: &controlapi.ProxyOpen{
			Machine: "baseline-user", Network: "unix", Address: "/tmp/echo.sock",
		}}},
		{Payload: &controlapi.ProxyRequest_Data{Data: []byte("relay bytes")}},
	} {
		if err := relay.Send(request); err != nil {
			t.Fatal(err)
		}
	}
	if err := relay.CloseSend(); err != nil {
		t.Fatal(err)
	}
	response, err := relay.Recv()
	if err != nil || string(response.GetData()) != "relay bytes" {
		t.Fatalf("relay response: %v, %v", response, err)
	}
	if _, err := relay.Recv(); err != io.EOF {
		t.Fatalf("relay did not finish: %v", err)
	}
}

type firstRunClient struct {
	controlapi.MachineServiceClient
	controlapi.SystemServiceClient
	lookupErr error
	managed   bool
	created   *controlapi.CreateMachineRequest
}

func (f *firstRunClient) GetMachine(context.Context, *controlapi.GetMachineRequest, ...grpc.CallOption) (*controlapi.GetMachineResponse, error) {
	return &controlapi.GetMachineResponse{}, f.lookupErr
}

func (f *firstRunClient) GetConfig(context.Context, *controlapi.GetConfigRequest, ...grpc.CallOption) (*controlapi.GetConfigResponse, error) {
	return &controlapi.GetConfigResponse{Entries: []*controlapi.ConfigEntry{{Key: "default_distro", Value: "debian"}}}, nil
}

func (f *firstRunClient) Status(context.Context, *controlapi.StatusRequest, ...grpc.CallOption) (*controlapi.StatusResponse, error) {
	return &controlapi.StatusResponse{ManagedVmCreation: f.managed}, nil
}

func (f *firstRunClient) CreateMachine(_ context.Context, req *controlapi.CreateMachineRequest, _ ...grpc.CallOption) (*controlapi.CreateMachineResponse, error) {
	f.created = req
	return &controlapi.CreateMachineResponse{}, nil
}

func TestInteractiveDefaultCreation(t *testing.T) {
	missing := status.Error(codes.NotFound, control.NoDefaultMachineMessage)
	for _, tc := range []struct {
		lookup   error
		managed  bool
		answer   string
		prompted bool
		created  bool
	}{
		{nil, true, "yes", false, false},
		{missing, false, "yes", false, false},
		{status.Error(codes.NotFound, "configured VM not found"), true, "yes", false, false},
		{missing, true, "", true, false},
		{missing, true, "yes\n", true, true},
	} {
		client := &firstRunClient{lookupErr: tc.lookup, managed: tc.managed}
		var prompt bytes.Buffer
		err := ensureInteractiveDefault(t.Context(), client, client, strings.NewReader(tc.answer), &prompt)
		want := tc.lookup
		if tc.created {
			want = nil
		}
		if err != want || (prompt.Len() > 0) != tc.prompted || (client.created != nil) != tc.created {
			t.Fatalf("lookup=%v managed=%v answer=%q: prompt=%q request=%v err=%v", tc.lookup, tc.managed, tc.answer, prompt.String(), client.created, err)
		}
		if tc.created && (client.created.GetDistro() != "debian" || !client.created.GetEnsureDefault()) {
			t.Fatalf("unexpected creation request: %v", client.created)
		}
	}
}
