package control

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type k3sEchoFixture struct {
	api.UnimplementedMachineServiceServer
	opened chan *api.ProxyOpen
}

func (f k3sEchoFixture) Proxy(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse]) error {
	request, err := stream.Recv()
	if err != nil {
		return err
	}
	f.opened <- request.GetOpen()
	for {
		request, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := stream.Send(&api.ProxyResponse{Data: request.GetData()}); err != nil {
			return err
		}
	}
}

func TestManagedK3sRelayRequiresPolicyAndUsesConfiguredPort(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "mach-k3s-relay-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	machine := dockerMachine(t, root, "mach-system", "fixture-id")
	machine.State.Name = "stopped"
	data, err := yaml.Marshal(machine)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machine.Directory, "machine.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	portListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := portListener.Addr().(*net.TCPAddr).Port
	portListener.Close()
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("k8s:\n  port: "+strconv.Itoa(port)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := &server{root: root}
	apiMachine := s.snapshot(mustLoadState(t, root).Config, machine)
	if err := s.startManagedK3sRelay(t.Context(), apiMachine); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("relay without policy = %v", err)
	}
	if err := writeDockerPolicy(root, dockerPolicy{Enabled: true, MachineID: machine.ID, Name: machine.Config.Name}); err != nil {
		t.Fatal(err)
	}

	controller, err := listenLocal(SocketPath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	opened := make(chan *api.ProxyOpen, 1)
	rpc := grpc.NewServer()
	api.RegisterMachineServiceServer(rpc, k3sEchoFixture{opened: opened})
	go rpc.Serve(controller)
	defer rpc.Stop()

	if err := s.startManagedK3sRelay(t.Context(), apiMachine); err != nil {
		t.Fatal(err)
	}
	defer s.stopManagedK3sRelay(context.Background())
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("kube")); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4)
	if _, err := io.ReadFull(conn, buffer); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if string(buffer) != "kube" {
		t.Fatalf("relay payload = %q", buffer)
	}
	select {
	case endpoint := <-opened:
		if endpoint.GetMachine() != machine.ID || endpoint.GetNetwork() != "tcp" || endpoint.GetAddress() != "127.0.0.1:6443" {
			t.Fatalf("guest endpoint = %#v", endpoint)
		}
	case <-time.After(time.Second):
		t.Fatal("guest endpoint was not opened")
	}
	if err := s.stopManagedK3sRelay(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond); err == nil {
		t.Fatal("K3s relay still accepted connections after stop")
	}
}

func mustLoadState(t *testing.T, root string) legacy.State {
	t.Helper()
	state, err := legacy.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return state
}
