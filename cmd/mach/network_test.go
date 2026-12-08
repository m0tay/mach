package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type networkTestController struct {
	api.UnimplementedMachineServiceServer
	api.UnimplementedSystemServiceServer
	create *api.CreateMachineRequest
	helper *api.HelperStatus
}

func (c *networkTestController) CreateMachine(_ context.Context, request *api.CreateMachineRequest) (*api.CreateMachineResponse, error) {
	c.create = request
	return &api.CreateMachineResponse{Operation: &api.Operation{Resource: request.GetDistro(), State: "created"}}, nil
}

func (c *networkTestController) ListMachines(context.Context, *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	return &api.ListMachinesResponse{Machines: []*api.Machine{{
		Id: "machine-id", Name: "dev", State: "running", IpAddress: "192.0.2.10",
		Network: &api.NetworkAttachment{Name: "devnet", Identity: "dev-v1", MacAddress: "02:00:00:00:00:01", Address: "192.0.2.10/24", State: "attached"},
	}}}, nil
}

func (c *networkTestController) ListNetworks(context.Context, *api.ListNetworksRequest) (*api.ListNetworksResponse, error) {
	if c.helper == nil {
		return nil, status.Error(codes.Unavailable, "helper down")
	}
	return &api.ListNetworksResponse{Helper: c.helper, Networks: []*api.NetworkDefinition{{
		Name: "devnet", Identity: "dev-v1", Mode: "shared", Cidr: "192.168.106.0/24", Mtu: 1500, Healthy: true,
		Machines: []*api.Machine{{Name: "dev", Network: &api.NetworkAttachment{Name: "devnet", Address: "192.0.2.10/24", State: "attached"}}},
	}}}, nil
}

func (c *networkTestController) GetNetwork(_ context.Context, request *api.GetNetworkRequest) (*api.GetNetworkResponse, error) {
	if request.GetName() != "devnet" {
		return nil, status.Error(codes.NotFound, "network "+request.GetName()+" not found")
	}
	return &api.GetNetworkResponse{Helper: c.helper, Network: &api.NetworkDefinition{Name: "devnet", Identity: "dev-v1", Mode: "shared", Cidr: "192.168.106.0/24", Healthy: true}}, nil
}

func startNetworkTestController(t *testing.T, controller *networkTestController) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("MACH_HOME", root)
	if err := os.MkdirAll(filepath.Dir(control.SocketPath(root)), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", control.SocketPath(root))
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	api.RegisterMachineServiceServer(server, controller)
	api.RegisterSystemServiceServer(server, controller)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
}

func TestNetworkCLI(t *testing.T) {
	controller := &networkTestController{helper: &api.HelperStatus{Available: true, Socket: "/tmp/mach-network.sock", Version: "1", Generation: "dev-v1"}}
	startNetworkTestController(t, controller)

	var out, errOut bytes.Buffer
	if code := run(t.Context(), "machctl", []string{"vm", "create", "debian", "--network", "devnet", "--share-users"}, &out, &errOut); code != 0 {
		t.Fatalf("create exit=%d stderr=%q", code, errOut.String())
	}
	if controller.create == nil || controller.create.GetNetwork() != "devnet" || !controller.create.GetShareUsers() {
		t.Fatalf("create request=%v", controller.create)
	}
	out.Reset()
	if code := run(t.Context(), "machctl", []string{"vm", "create", "debian"}, &out, &errOut); code != 0 || controller.create.GetNetwork() != "" {
		t.Fatalf("NAT create exit=%d request=%v stderr=%q", code, controller.create, errOut.String())
	}

	out.Reset()
	if code := run(t.Context(), "machctl", []string{"network", "ls"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "NAME") || !strings.Contains(out.String(), "devnet") {
		t.Fatalf("network ls exit=%d out=%q", code, out.String())
	}
	out.Reset()
	if code := run(t.Context(), "machctl", []string{"network", "inspect", "devnet"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "identity") {
		t.Fatalf("network inspect exit=%d out=%q", code, out.String())
	}
	out.Reset()
	if code := run(t.Context(), "machctl", []string{"network", "inspect", "missing"}, &out, &errOut); code != exitFailure {
		t.Fatalf("missing network exit=%d stderr=%q", code, errOut.String())
	}
	out.Reset()
	if code := run(t.Context(), "machctl", []string{"network", "status", "devnet"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "ATTACHMENT") || !strings.Contains(out.String(), "devnet") {
		t.Fatalf("network status exit=%d out=%q", code, out.String())
	}
	out.Reset()
	if code := run(t.Context(), "machctl", []string{"network", "status", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("network status json exit=%d stderr=%q", code, errOut.String())
	}
	var value map[string]any
	if err := json.Unmarshal(out.Bytes(), &value); err != nil || value["helper"] == nil || strings.Contains(out.String(), "vmnet") {
		t.Fatalf("network status json=%q err=%v", out.String(), err)
	}
}

func TestNetworkCLIHelperUnavailableAndParsing(t *testing.T) {
	controller := &networkTestController{helper: nil}
	startNetworkTestController(t, controller)
	var out, errOut bytes.Buffer
	if code := run(t.Context(), "machctl", []string{"network", "ls"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "helper: unavailable") || !strings.Contains(out.String(), "programs.mach.networking") {
		t.Fatalf("unavailable network ls exit=%d out=%q stderr=%q", code, out.String(), errOut.String())
	}
	if code := run(t.Context(), "machctl", []string{"vm", "create", "debian", "--isolated", "--network", "devnet"}, &out, &errOut); code != exitUsage || !strings.Contains(errOut.String(), "mutually exclusive") {
		t.Fatalf("network/isolation exit=%d stderr=%q", code, errOut.String())
	}
	if parsed, ok := parseAdminCommand([]string{"network", "status", "devnet"}); !ok || parsed.name != "devnet" {
		t.Fatalf("network status parse=%+v ok=%v", parsed, ok)
	}
	portal, err := parsePortal([]string{"network", "status"}, "/tmp", os.LookupEnv)
	if err != nil || len(portal.GetArguments()) != 2 || portal.GetArguments()[0] != "network" || portal.GetArguments()[1] != "status" {
		t.Fatalf("mach portal intercepted network: args=%v err=%v", portal.GetArguments(), err)
	}
}

type networkCompletionFixture struct{ fakeCompletionSource }

func (networkCompletionFixture) Networks(context.Context) ([]string, error) {
	return []string{"devnet", "lan"}, nil
}

func TestNetworkCompletion(t *testing.T) {
	source := networkCompletionFixture{}
	got := completeMachctl(t.Context(), source, []string{"vm", "create", "--network", "d"})
	if len(got) != 1 || got[0].Value != "devnet" {
		t.Fatalf("network completion=%v", got)
	}
	if !completionNeedsSource([]string{"vm", "create", "--network", ""}) {
		t.Fatal("network value completion did not request a source")
	}
	got = completeMachctl(t.Context(), source, []string{"network", "inspect", "d"})
	if len(got) != 1 || got[0].Value != "devnet" {
		t.Fatalf("network inspect completion=%v", got)
	}
}
