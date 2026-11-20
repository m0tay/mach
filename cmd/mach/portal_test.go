package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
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
	api.UnimplementedMachineServiceServer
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
	socket := control.SocketPath(root)
	if err := os.Mkdir(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	api.RegisterMachineServiceServer(server, fixtureExecServer{})
	go server.Serve(listener)
	defer server.Stop()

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
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code := runPortal(ctx, []string{"start", "$literal"}, read, &stdout, &stderr)
	if code != 255 || stdout.String() != "input" || stderr.String() != "diagnostic" {
		t.Fatalf("portal stdout=%q stderr=%q exit=%d", stdout.String(), stderr.String(), code)
	}
}
