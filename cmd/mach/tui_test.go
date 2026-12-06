package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
)

type tuiTestController struct {
	api.UnimplementedMachineServiceServer
	api.UnimplementedEngineServiceServer
	called        []string
	includeSystem bool
}

func (c *tuiTestController) ListMachines(_ context.Context, request *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	c.includeSystem = request.GetIncludeSystem()
	return &api.ListMachinesResponse{Machines: []*api.Machine{
		{Name: "dev", State: "running", Distro: "debian", IpAddress: "192.0.2.2", Cpus: 2, MemoryMib: 2048, DiskGib: 20, DefaultMachine: true},
		{Name: "mach-system", State: "stopped", Distro: "debian", System: true},
	}}, nil
}

func (c *tuiTestController) StartMachine(_ context.Context, request *api.StartMachineRequest) (*api.StartMachineResponse, error) {
	c.called = append(c.called, "start "+request.GetName())
	return &api.StartMachineResponse{}, nil
}

func (c *tuiTestController) StopMachine(_ context.Context, request *api.StopMachineRequest) (*api.StopMachineResponse, error) {
	c.called = append(c.called, "stop "+request.GetName())
	return &api.StopMachineResponse{}, nil
}

func (c *tuiTestController) GetEngine(_ context.Context, request *api.GetEngineRequest) (*api.GetEngineResponse, error) {
	return &api.GetEngineResponse{Engine: &api.Engine{Name: request.GetName(), State: "running", Diagnostic: request.GetName() + " ready"}}, nil
}

func startTUITestController(t *testing.T) (*tuiTestController, *grpc.ClientConn) {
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
	controller := &tuiTestController{}
	api.RegisterMachineServiceServer(server, controller)
	api.RegisterEngineServiceServer(server, controller)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	conn, err := control.Connect(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return controller, conn
}

func TestControllerBackend(t *testing.T) {
	controller, conn := startTUITestController(t)
	backend := controllerBackend{conn: conn}
	vms, engines, err := backend.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantVMs := []tui.VM{
		{Name: "dev", State: "running", Distro: "debian", IP: "192.0.2.2", CPUs: 2, MemoryMiB: 2048, DiskGiB: 20, Default: true},
		{Name: "mach-system", State: "stopped", Distro: "debian", System: true},
	}
	wantEngines := []tui.Engine{{Name: "docker", State: "running", Detail: "docker ready"}, {Name: "k3s", State: "running", Detail: "k3s ready"}}
	if !reflect.DeepEqual(vms, wantVMs) || !reflect.DeepEqual(engines, wantEngines) {
		t.Fatalf("List() = %#v, %#v; want %#v, %#v", vms, engines, wantVMs, wantEngines)
	}
	if !controller.includeSystem {
		t.Error("List() did not include system VMs")
	}
	if err := backend.Start(t.Context(), "dev"); err != nil {
		t.Fatal(err)
	}
	if err := backend.Stop(t.Context(), "dev"); err != nil {
		t.Fatal(err)
	}
	if got, want := controller.called, []string{"start dev", "stop dev"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RPCs = %v, want %v", got, want)
	}
}

func TestControllerBackendShellCommand(t *testing.T) {
	cmd := (controllerBackend{}).ShellCommand("dev")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if cmd == nil || cmd.Path != self || !reflect.DeepEqual(cmd.Args, []string{"mach", "-m", "dev"}) {
		t.Fatalf("ShellCommand() = %#v, want path %q and args %q", cmd, self, []string{"mach", "-m", "dev"})
	}
}

func TestTUIRequiresTerminal(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), "machctl", []string{"tui"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if got, want := stderr.String(), "machctl tui needs a terminal\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}
