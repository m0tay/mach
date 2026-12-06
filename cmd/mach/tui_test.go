package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
)

type tuiTestController struct {
	api.UnimplementedMachineServiceServer
	api.UnimplementedEngineServiceServer
	api.UnimplementedSystemServiceServer
	called        []string
	includeSystem bool
	statusVersion string
	statusErr     error
	consoleLog    string
	workerLog     string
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

func (c *tuiTestController) Status(context.Context, *api.StatusRequest) (*api.StatusResponse, error) {
	if c.statusErr != nil {
		return nil, c.statusErr
	}
	return &api.StatusResponse{Version: c.statusVersion}, nil
}

func (c *tuiTestController) StreamMachineLogs(request *api.StreamMachineLogsRequest, stream grpc.ServerStreamingServer[api.StreamMachineLogsResponse]) error {
	text := c.workerLog
	if request.GetConsole() {
		text = c.consoleLog
	}
	if text != "" {
		return stream.Send(&api.StreamMachineLogsResponse{Data: []byte(text)})
	}
	return nil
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
	api.RegisterSystemServiceServer(server, controller)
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

func TestTUILogsFallback(t *testing.T) {
	controller, conn := startTUITestController(t)
	lines := make([]string, 201)
	for i := range lines {
		lines[i] = fmt.Sprintf("console %d", i)
	}
	controller.consoleLog = strings.Join(lines, "\n") + "\n"
	controller.workerLog = "worker output\n"
	backend := controllerBackend{conn: conn}

	got, err := backend.Logs(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Join(lines[1:], "\n") + "\n"; got != want {
		t.Errorf("Logs() = %q, want %q", got, want)
	}

	controller.consoleLog = ""
	got, err = backend.Logs(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	if want := "worker output\n"; got != want {
		t.Errorf("Logs() fallback = %q, want %q", got, want)
	}
}

func TestTUILogsEmpty(t *testing.T) {
	_, conn := startTUITestController(t)
	got, err := (controllerBackend{conn: conn}).Logs(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	if want := "no log output yet for dev"; got != want {
		t.Errorf("Logs() = %q, want %q", got, want)
	}
}

func TestControllerVersion(t *testing.T) {
	controller, conn := startTUITestController(t)
	controller.statusVersion = "0.99.0"
	if got, want := controllerVersion(t.Context(), conn, "0.18.0"), "0.99.0"; got != want {
		t.Errorf("controllerVersion() = %q, want %q", got, want)
	}

	controller.statusVersion = ""
	if got, want := controllerVersion(t.Context(), conn, "0.18.0"), "0.18.0"; got != want {
		t.Errorf("controllerVersion() fallback = %q, want %q", got, want)
	}
	controller.statusErr = fmt.Errorf("status unavailable")
	if got, want := controllerVersion(t.Context(), conn, "0.18.0"), "0.18.0"; got != want {
		t.Errorf("controllerVersion() error fallback = %q, want %q", got, want)
	}
}

func TestBareAdminRequiresTerminal(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), "machctl", nil, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "interactive dashboard") {
		t.Errorf("stderr = %q, want usage overview", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

func TestTUICommands(t *testing.T) {
	commands := tuiCommands(nil)
	seen := make(map[string]tui.Command, len(commands))
	for _, command := range commands {
		seen[strings.Join(command.Path, " ")] = command
	}
	for _, name := range []string{"docker start", "vm stop", "config set"} {
		if _, ok := seen[name]; !ok {
			t.Errorf("TUI command list omitted %s", name)
		}
	}
	for _, name := range tuiCommandExclusions {
		if _, ok := seen[name]; ok {
			t.Errorf("TUI command list included excluded %s", name)
		}
	}
	if command := seen["vm stop"]; command.Args == nil || tuiArgumentKind(command.Usage, command.Path) != "MACHINE" {
		t.Error("vm stop should complete MACHINE arguments")
	}
	if command := seen["config set"]; command.Args == nil {
		t.Error("config set should complete config keys")
	}
}

func TestTUICommandExecReturnsOutputAndExitStatus(t *testing.T) {
	self := filepath.Join(t.TempDir(), "machctl-helper")
	if err := os.WriteFile(self, []byte("#!/bin/sh\nprintf 'helper output %s\\n' \"$1\"\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldExecutable := tuiExecutable
	tuiExecutable = func() (string, error) { return self, nil }
	t.Cleanup(func() { tuiExecutable = oldExecutable })

	output, err := tuiCommandExec(t.Context(), []string{"version"})
	if !strings.Contains(output, "helper output version") || err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("output=%q err=%v", output, err)
	}
}
