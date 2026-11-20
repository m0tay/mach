package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
)

func TestPortalOptions(t *testing.T) {
	lookup := func(name string) (string, bool) { return "inherited", name == "TOKEN" }
	start, err := parsePortal([]string{"-m", "vm", "-u", "root", "-e", "TOKEN", "-e", "EMPTY=", "start", "--help"}, "/Users/test", lookup)
	if err != nil || start.GetMachine() != "vm" || start.GetUser() != "root" ||
		start.GetWorkingDirectory() != "/Users/test" ||
		!slices.Equal(start.GetEnvironment(), []string{"TOKEN=inherited", "EMPTY="}) ||
		!slices.Equal(start.GetArguments(), []string{"start", "--help"}) {
		t.Fatalf("parse portal prefix: %v, %v", start, err)
	}
	start, err = parsePortal([]string{"-C", "/tmp", "--", "-guest"}, "/UsersBackup/test", lookup)
	if err != nil || start.GetWorkingDirectory() != "/tmp" || !slices.Equal(start.GetArguments(), []string{"-guest"}) {
		t.Fatalf("parse portal delimiter: %v, %v", start, err)
	}
	if _, err := parsePortal([]string{"-e", "MISSING"}, "", lookup); err == nil {
		t.Fatal("missing inherited environment variable should fail")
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
}
