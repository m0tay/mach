package control

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type dockerPingFixture struct {
	api.UnimplementedMachineServiceServer
}

func TestManagedDockerRelayRequiresExactEnabledImportedMachine(t *testing.T) {
	root := t.TempDir()
	machine := dockerMachine(t, root, "mach-system", "fixture-id")
	machine.State.Name = "stopped"
	data, err := yaml.Marshal(machine)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machine.Directory, "machine.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := authorizeManagedDockerRelay(root, machine.ID); err == nil {
		t.Fatal("managed relay accepted missing opt-in policy")
	}
	if err := writeDockerPolicy(root, dockerPolicy{Enabled: false, MachineID: machine.ID, Name: machine.Config.Name}); err != nil {
		t.Fatal(err)
	}
	if err := authorizeManagedDockerRelay(root, machine.ID); err == nil {
		t.Fatal("managed relay accepted disabled policy")
	}
	if err := writeDockerPolicy(root, dockerPolicy{Enabled: true, MachineID: machine.ID, Name: machine.Config.Name}); err != nil {
		t.Fatal(err)
	}
	if err := authorizeManagedDockerRelay(root, "other-id"); err == nil {
		t.Fatal("managed relay accepted a different requested machine")
	}
	if err := authorizeManagedDockerRelay(root, machine.ID); err != nil {
		t.Fatalf("managed relay rejected exact imported opt-in: %v", err)
	}
	if err := os.Remove(filepath.Join(machine.Directory, dockerImportProvenanceFile)); err != nil {
		t.Fatal(err)
	}
	if err := authorizeManagedDockerRelay(root, machine.ID); err == nil {
		t.Fatal("managed relay accepted machine after provenance removal")
	}
}

func (dockerPingFixture) Proxy(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse]) error {
	request, err := stream.Recv()
	if err != nil {
		return err
	}
	open := request.GetOpen()
	if open.GetMachine() != "fixture-id" || open.GetNetwork() != "unix" || open.GetAddress() != "/var/run/docker.sock" {
		return status.Error(codes.InvalidArgument, "incorrect Docker relay endpoint")
	}
	var header strings.Builder
	for !strings.Contains(header.String(), "\r\n\r\n") {
		request, err := stream.Recv()
		if err != nil {
			return err
		}
		header.Write(request.GetData())
	}
	if !strings.HasPrefix(header.String(), "GET /_ping HTTP/1.1\r\n") {
		return status.Error(codes.InvalidArgument, "incorrect HTTP ping request")
	}
	return stream.Send(&api.ProxyResponse{Data: []byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nOK")})
}

func TestDockerRelayPing(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "mach-relay-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	controller, err := listenLocal(SocketPath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	rpc := grpc.NewServer()
	api.RegisterMachineServiceServer(rpc, dockerPingFixture{})
	go rpc.Serve(controller)
	defer rpc.Stop()
	client, err := Connect(root)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	path := filepath.Join(root, "run", "docker.sock")
	listener, err := listenLocal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	var diagnostics bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- serveDockerConnections(ctx, listener, api.NewMachineServiceClient(client), "fixture-id", &diagnostics)
	}()
	ok := dockerResponds(ctx, path)
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("Docker fixture did not respond: %s", diagnostics.String())
	}
}
