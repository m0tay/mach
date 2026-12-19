package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
)

type contractController struct {
	api.UnimplementedMachineServiceServer
	api.UnimplementedSystemServiceServer
	api.UnimplementedEngineServiceServer
}

func contractMachine() *api.Machine {
	return &api.Machine{
		Id: "machine-id", Name: "machine", Distro: "debian", Architecture: "arm64", Cpus: 2,
		MemoryMib: 3072, DiskGib: 20, State: "running", IpAddress: "192.0.2.1", Pid: 42,
		Isolated: true, System: true, DefaultMachine: true,
		Network: &api.NetworkAttachment{Name: "devnet", Identity: "dev-v1", MacAddress: "02:00:00:00:00:02", Address: "192.0.2.1/24", State: "attached"},
	}
}

func (contractController) ListMachines(context.Context, *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	return &api.ListMachinesResponse{Machines: []*api.Machine{contractMachine()}}, nil
}

func (contractController) GetMachine(context.Context, *api.GetMachineRequest) (*api.GetMachineResponse, error) {
	return &api.GetMachineResponse{Machine: contractMachine()}, nil
}

func (contractController) Status(context.Context, *api.StatusRequest) (*api.StatusResponse, error) {
	return &api.StatusResponse{Version: "1.0.0", State: "ready", SocketPath: "socket", ManagedVmCreation: true}, nil
}

func (contractController) GetEngine(_ context.Context, request *api.GetEngineRequest) (*api.GetEngineResponse, error) {
	return &api.GetEngineResponse{Engine: &api.Engine{
		Name: request.GetName(), Kind: "engine", Version: "1", State: "running", Primary: true, Compatible: true,
		Diagnostic: "", Clusters: []*api.Cluster{{Id: "cluster", State: "running"}},
	}}, nil
}

func (contractController) SetEngineState(_ context.Context, request *api.SetEngineStateRequest) (*api.SetEngineStateResponse, error) {
	return &api.SetEngineStateResponse{Operation: &api.Operation{Resource: request.GetName(), State: request.GetDesiredState()}}, nil
}

func startContractController(t *testing.T) {
	t.Helper()
	root, err := os.MkdirTemp(os.TempDir(), "mach-contract-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("MACH_HOME", root)
	if err := os.MkdirAll(filepath.Dir(control.SocketPath(root)), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", control.SocketPath(root))
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	controller := contractController{}
	api.RegisterMachineServiceServer(server, controller)
	api.RegisterSystemServiceServer(server, controller)
	api.RegisterEngineServiceServer(server, controller)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
}

func TestJSONContractFields(t *testing.T) {
	startContractController(t)
	machineFields := []string{"architecture", "cpus", "default_machine", "disk_gib", "distro", "id", "ip_address", "isolated", "memory_mib", "name", "network", "pid", "problem", "shares", "state", "system"}
	engineFields := []string{"clusters", "compatible", "diagnostic", "kind", "name", "primary", "state", "version"}
	for _, test := range []struct {
		args   string
		fields map[string][]string
	}{
		{"vm ls --json", map[string][]string{"": {"machines"}, "machines[]": machineFields, "machines[].network": {"address", "identity", "mac_address", "name", "state"}}},
		{"vm inspect --json", map[string][]string{"": {"machine"}, "machine": machineFields, "machine.network": {"address", "identity", "mac_address", "name", "state"}}},
		{"system status --json", map[string][]string{"": {"managed_vm_creation", "socket_path", "started_at", "state", "version"}}},
		{"docker status --json", map[string][]string{"": {"engine"}, "engine": engineFields, "engine.clusters[]": {"id", "state"}}},
		{"k8s status --json", map[string][]string{"": {"engine"}, "engine": engineFields, "engine.clusters[]": {"id", "state"}}},
		{"builder status --json", map[string][]string{"": {"engine"}, "engine": engineFields, "engine.clusters[]": {"id", "state"}}},
		{"network status --json", map[string][]string{"": {"helper", "machines"}, "helper": {"available", "generation", "message", "socket", "version"}, "machines[]": machineFields, "machines[].network": {"address", "identity", "mac_address", "name", "state"}}},
	} {
		t.Run(test.args, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(t.Context(), "machctl", splitContractArgs(test.args), &stdout, &stderr); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			var value any
			if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
				t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
			}
			if got := contractFieldSets(value); !reflect.DeepEqual(got, test.fields) {
				t.Errorf("field sets = %#v, want %#v", got, test.fields)
			}
		})
	}
}

func TestLinuxBuilderCLIRPC(t *testing.T) {
	startContractController(t)
	for _, test := range []struct{ verb, state string }{
		{"enable", "enabled"}, {"disable", "disabled"}, {"gc", "gc"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), "machctl", []string{"builder", test.verb}, &stdout, &stderr); code != 0 {
			t.Fatalf("builder %s exit=%d stdout=%q stderr=%q", test.verb, code, stdout.String(), stderr.String())
		}
		if want := "linux-builder: " + test.state + "\n"; stdout.String() != want {
			t.Fatalf("builder %s output = %q, want %q", test.verb, stdout.String(), want)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), "machctl", []string{"builder", "status", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("builder status exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var response struct {
		Engine struct{ Name string }
	}
	if err := json.Unmarshal(stdout.Bytes(), &response); err != nil || response.Engine.Name != "linux-builder" {
		t.Fatalf("builder status = %q, error = %v", stdout.String(), err)
	}
}

func splitContractArgs(args string) []string {
	var result []string
	for _, arg := range bytes.Fields([]byte(args)) {
		result = append(result, string(arg))
	}
	return result
}

func contractFieldSets(value any) map[string][]string {
	sets := make(map[string][]string)
	var visit func(any, string)
	visit = func(value any, path string) {
		switch value := value.(type) {
		case map[string]any:
			for key := range value {
				sets[path] = append(sets[path], key)
			}
			slices.Sort(sets[path])
			for key, child := range value {
				visit(child, joinContractPath(path, key))
			}
		case []any:
			if len(value) != 0 {
				visit(value[0], path+"[]")
			}
		}
	}
	visit(value, "")
	return sets
}

func joinContractPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func TestExitCodeContract(t *testing.T) {
	for name, got := range map[string]int{
		"failure": exitFailure, "usage": exitUsage, "not found": exitNotFound,
		"conflict": exitConflict, "unavailable": exitUnavailable,
	} {
		want := map[string]int{"failure": 1, "usage": 2, "not found": 3, "conflict": 4, "unavailable": 5}[name]
		if got != want {
			t.Errorf("%s exit code = %d, want %d", name, got, want)
		}
	}
}
