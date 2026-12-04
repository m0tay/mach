package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestReadOnlyController(t *testing.T) {
	// A short root also fits Darwin's Unix socket path limit.
	root, err := os.MkdirTemp("/tmp", "mach-port-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("MACH_HOME", root)

	fixture := filepath.Join("..", "..", "tests", "fixtures", "rust-v0.15.0")
	for target, source := range map[string]string{
		"config.yaml":                         "config.yaml",
		"machines/baseline-user/machine.yaml": "machine.yaml",
		"machines/mach-system/machine.json":   "machine.json",
	} {
		destination := filepath.Join(root, target)
		data, err := os.ReadFile(filepath.Join(fixture, source))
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

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan int, 1)
	var daemonOut, daemonErr bytes.Buffer
	go func() { done <- run(ctx, "machd", nil, &daemonOut, &daemonErr) }()
	defer func() {
		cancel()
		if code := <-done; code != 0 {
			t.Errorf("machd exited %d: %s", code, daemonErr.String())
		}
		info, err := os.Lstat(control.SocketPath(root))
		if !os.IsNotExist(err) {
			t.Errorf("socket remained after shutdown: %v, %v", info, err)
		}
	}()

	for {
		info, err := os.Stat(control.SocketPath(root))
		if err == nil && info.Mode().Perm() == 0o600 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("controller socket did not become ready")
		case <-time.After(5 * time.Millisecond):
		}
	}

	if err := waitForController(ctx, root); err != nil {
		t.Fatalf("controller readiness: %v", err)
	}

	id := sha256.Sum256([]byte("0d845319-07d3-4c91-b9d8-b185b5ca82fd"))
	for stamp, contents := range map[string]string{"20260101": "old log", "20260102": "new log"} {
		name := fmt.Sprintf("worker-%x-%s-test.log", id[:8], stamp)
		if err := os.WriteFile(filepath.Join(root, "run", name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	startCode, startMessage := exitUnavailable, "native VM workers require"
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		startCode, startMessage = exitConflict, "resolve VM disk"
	}
	for _, tc := range []struct {
		args   string
		code   int
		want   string
		absent string
	}{
		{"network status", 0, "No vmnet reservations configured", ""},
		{"network status --json", 0, `{"machines":[]}`, ""},
		{"config get default_memory_mib", 0, "3072", ""},
		{"config list --json", 0, `"key":"default_disk_gib"`, ""},
		{"config get missing", exitNotFound, "not found", ""},
		{"config set default_disk_gib 0", exitUsage, "must be an integer", ""},
		{"system logs", 0, "controller.started", ""},
		{"system logs --json", 0, `"kind":"controller.started"`, ""},
		{"system status --json", 0, `"state":"ready"`, ""},
		{"vm ls", 0, "baseline-user\tubuntu\tstopped", "mach-system"},
		{"vm ls --system", 0, "mach-system\tubuntu\tstopped", ""},
		{"k8s status --json", 0, `"name":"k3s"`, ""},
		{"k8s status", 0, "K3s compatibility (", "Apple container"},
		{"docker status --json", 0, `"state":"unavailable"`, ""},
		{"vm inspect --json", 0, `"default_machine":true`, ""},
		{"vm logs", 0, "new log", "old log"},
		{"vm logs baseline-user --json", 0, `"data":"bmV3IGxvZw=="`, ""},
		{"vm logs mach-system", exitNotFound, "no worker log", ""},
		{"vm inspect missing", exitNotFound, "not found", ""},
		{"vm start baseline-user", startCode, startMessage, ""},
		{"vm stop baseline-user", exitNotFound, "no controller-owned worker", ""},
		{"vm ls --unknown", exitUsage, "Usage:", ""},
		{"vm run --rm alpine", exitUsage, "Usage:", ""},
		{"system migrate", 0, "Configuration uses schema 2", ""},
		{"system migrate", 0, "Configuration already uses schema 2", ""},
		{"system migrate --rollback", 0, "Configuration uses schema 1", ""},
		{"system migrate --rollback", 0, "Configuration already uses schema 1", ""},
	} {
		var stdout, stderr bytes.Buffer
		code := run(ctx, "machctl", strings.Fields(tc.args), &stdout, &stderr)
		output := stdout.String()
		if code != 0 {
			output = stderr.String()
		}
		if code != tc.code || !strings.Contains(output, tc.want) ||
			tc.absent != "" && strings.Contains(output, tc.absent) {
			t.Errorf("%s exited %d, output %q", tc.args, code, output)
		}
	}

	conn, err := control.Connect(root)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := api.NewSystemServiceClient(conn)
	type migrationCall struct {
		response *api.MigrateResponse
		err      error
	}
	calls := make(chan migrationCall, 4)
	for range cap(calls) {
		go func() {
			response, err := client.Migrate(ctx, &api.MigrateRequest{})
			calls <- migrationCall{response, err}
		}()
	}
	changes := 0
	for range cap(calls) {
		result := <-calls
		if result.err != nil || result.response.GetSchemaVersion() != 2 {
			t.Fatalf("concurrent migration: %v, %v", result.response, result.err)
		}
		if result.response.GetChanged() {
			changes++
		}
	}
	if changes != 1 {
		t.Fatalf("expected one concurrent request to commit migration, got %d", changes)
	}
	if _, err := client.Migrate(ctx, &api.MigrateRequest{Rollback: true}); err != nil {
		t.Fatal(err)
	}

	noDeadline, stop := context.WithCancel(context.Background())
	defer stop()
	if _, err := client.Status(noDeadline, &api.StatusRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unary call without deadline: %v", err)
	}
	events, err := client.WatchEvents(ctx, &api.WatchEventsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	event, err := events.Recv()
	if err != nil || event.GetSequence() != 1 || event.GetKind() != "controller.started" {
		t.Fatalf("startup event: %v, %v", event, err)
	}
	events, err = client.WatchEvents(ctx, &api.WatchEventsRequest{AfterSequence: 4})
	if err != nil {
		t.Fatal(err)
	}
	event, err = events.Recv()
	if err != nil || event.GetSequence() != 5 || event.GetKind() != "metadata.rolled_back" {
		t.Fatalf("resume after migration: %v, %v", event, err)
	}
	events, err = client.WatchEvents(ctx, &api.WatchEventsRequest{AfterSequence: 99})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := events.Recv(); status.Code(err) != codes.OutOfRange {
		t.Fatalf("future sequence: %v", err)
	}
}

func TestParseMachineMutationCommands(t *testing.T) {
	cloned, ok := parseAdminCommand(strings.Fields("vm clone dev dev-copy"))
	if !ok || cloned.command != "vm clone" || cloned.source != "dev" || cloned.name != "dev-copy" {
		t.Fatalf("clone parse: %+v, %v", cloned, ok)
	}
	created, ok := parseAdminCommand(strings.Fields("vm create debian --name dev --image /tmp/base.raw --cpus 4 --memory 4096 --disk 30 --isolated"))
	if !ok || created.command != "vm create" || created.distro != "debian" || created.name != "dev" ||
		created.image != "/tmp/base.raw" || created.cpus != 4 || created.memory != 4096 || created.disk != 30 || !created.isolated {
		t.Fatalf("create parse: %+v, %v", created, ok)
	}
	shared, ok := parseAdminCommand(strings.Fields("vm create debian --vmnet-shared --vmnet 192.168.75.0/24 192.168.75.28"))
	if !ok || !shared.vmnetShared || shared.vmnetSubnet != "192.168.75.0/24" || shared.vmnetGuestIP != "192.168.75.28" {
		t.Fatalf("shared vmnet parse: %+v, %v", shared, ok)
	}
	removed, ok := parseAdminCommand(strings.Fields("vm rm dev --force"))
	if !ok || removed.name != "dev" || !removed.force {
		t.Fatalf("remove parse: %+v, %v", removed, ok)
	}
	if current, ok := parseAdminCommand(strings.Fields("vm default")); !ok || current.name != "" {
		t.Fatalf("default query parse: %+v, %v", current, ok)
	}
	if selected, ok := parseAdminCommand(strings.Fields("vm default dev")); !ok || selected.name != "dev" {
		t.Fatalf("default selection parse: %+v, %v", selected, ok)
	}
	if restarted, ok := parseAdminCommand(strings.Fields("vm restart dev")); !ok || restarted.name != "dev" {
		t.Fatalf("restart parse: %+v, %v", restarted, ok)
	}
	for _, invalid := range []string{"vm clone", "vm clone dev", "vm clone dev copy extra", "vm create", "vm create debian --cpus nope", "vm create debian --vmnet-shared", "vm rm", "vm default one two"} {
		if parsed, ok := parseAdminCommand(strings.Fields(invalid)); ok {
			t.Errorf("invalid command accepted: %q => %+v", invalid, parsed)
		}
	}
}

type restartClient struct {
	api.MachineServiceClient
	stopErr error
	calls   []string
}

func (c *restartClient) GetMachine(_ context.Context, req *api.GetMachineRequest, _ ...grpc.CallOption) (*api.GetMachineResponse, error) {
	c.calls = append(c.calls, "get:"+req.GetName())
	return &api.GetMachineResponse{Machine: &api.Machine{Id: "machine-id"}}, nil
}

func (c *restartClient) StopMachine(_ context.Context, req *api.StopMachineRequest, _ ...grpc.CallOption) (*api.StopMachineResponse, error) {
	c.calls = append(c.calls, "stop:"+req.GetName())
	return &api.StopMachineResponse{}, c.stopErr
}

func (c *restartClient) StartMachine(_ context.Context, req *api.StartMachineRequest, _ ...grpc.CallOption) (*api.StartMachineResponse, error) {
	c.calls = append(c.calls, "start:"+req.GetName())
	return &api.StartMachineResponse{}, nil
}

func TestRestartUsesResolvedIDAndWaitsForStop(t *testing.T) {
	for _, tc := range []struct {
		stopCode codes.Code
		wantCode codes.Code
		calls    string
	}{
		{codes.OK, codes.OK, "get: stop:machine-id start:machine-id"},
		{codes.NotFound, codes.OK, "get: stop:machine-id start:machine-id"},
		{codes.Aborted, codes.Aborted, "get: stop:machine-id"},
	} {
		client := &restartClient{stopErr: status.Error(tc.stopCode, "stop result")}
		_, err := restartMachine(t.Context(), client, "")
		if status.Code(err) != tc.wantCode || strings.Join(client.calls, " ") != tc.calls {
			t.Errorf("stop=%v: calls %v, err %v", tc.stopCode, client.calls, err)
		}
	}
}

func TestMutationResponseFormattingIsExhaustive(t *testing.T) {
	operation := &api.Operation{Resource: "debian", State: "running"}
	for _, response := range []proto.Message{
		&api.CreateMachineResponse{Operation: operation},
		&api.CloneMachineResponse{Operation: operation},
		&api.StartMachineResponse{Operation: operation},
		&api.StopMachineResponse{Operation: operation},
		&api.DeleteMachineResponse{Operation: operation},
	} {
		var output bytes.Buffer
		if err := printResponse(&output, response, false); err != nil || output.String() != "debian: running\n" {
			t.Fatalf("%T output %q, %v", response, output.String(), err)
		}
	}
	if err := printResponse(io.Discard, &emptypb.Empty{}, false); err == nil {
		t.Fatal("unknown response silently produced empty output")
	}
	if err := printResponse(io.Discard, &api.CloneMachineResponse{}, false); err == nil {
		t.Fatal("incomplete operation silently succeeded")
	}
	var dockerOutput bytes.Buffer
	if err := printResponse(&dockerOutput, &api.SetEngineStateResponse{Operation: &api.Operation{Resource: "docker", State: "running"}}, false); err != nil || dockerOutput.String() != "docker: running\n" {
		t.Fatalf("Docker output %q, %v", dockerOutput.String(), err)
	}
	var containerOutput bytes.Buffer
	if err := printResponse(&containerOutput, &api.SetEngineStateResponse{Operation: &api.Operation{Resource: "container", State: "running"}}, false); err != nil || containerOutput.String() != "Apple container running\n" {
		t.Fatalf("Apple container output %q, %v", containerOutput.String(), err)
	}
	if err := printResponse(io.Discard, &api.SetEngineStateResponse{}, false); err == nil {
		t.Fatal("incomplete engine operation silently succeeded")
	}
}

func TestDockerMutationContract(t *testing.T) {
	for command, desired := range map[string]string{
		"docker enable": "enabled", "docker disable": "disabled", "docker start": "running",
		"docker stop": "stopped", "docker restart": "restarted",
	} {
		engine, got, ok := engineStateRequest(command)
		if !ok || engine != "docker" || got != desired {
			t.Errorf("%s mapped to %q %q, %v", command, engine, got, ok)
		}
		if got := adminCommandTimeout(command); got != 5*time.Minute {
			t.Errorf("%s timeout = %s", command, got)
		}
		args := strings.Fields(command)
		parsed, ok := parseAdminCommand(args)
		if !ok || parsed.command != command {
			t.Errorf("%s did not parse: %#v, %v", command, parsed, ok)
		}
		for _, suffix := range []string{"--json", "extra"} {
			if _, ok := parseAdminCommand(append(append([]string(nil), args...), suffix)); ok {
				t.Errorf("%s accepted %s", command, suffix)
			}
		}
	}
	if _, _, ok := engineStateRequest("docker status"); ok {
		t.Fatal("docker status treated as a mutation")
	}
}

func TestDockerImportContract(t *testing.T) {
	directory := filepath.Join(string(filepath.Separator), "tmp", "stopped-mach-system")
	parsed, ok := parseAdminCommand([]string{"docker", "import", directory})
	if !ok || parsed.command != "docker import" || parsed.sourceDirectory != directory {
		t.Fatalf("docker import did not parse: %#v, %v", parsed, ok)
	}
	if got := adminCommandTimeout(parsed.command); got != 10*time.Minute {
		t.Fatalf("docker import timeout = %s", got)
	}
	for _, args := range [][]string{
		{"docker", "import"},
		{"docker", "import", "relative"},
		{"docker", "import", directory + string(filepath.Separator) + ".."},
		{"docker", "import", directory, "extra"},
		{"docker", "import", directory, "--json"},
	} {
		if _, ok := parseAdminCommand(args); ok {
			t.Errorf("accepted invalid import arguments %q", args)
		}
	}
	if isDockerMutation("docker import") {
		t.Fatal("docker import would mutate the host Docker context")
	}
	var output bytes.Buffer
	operation := &api.ImportDockerResponse{Operation: &api.Operation{Resource: "mach-system", State: "imported"}}
	if err := printResponse(&output, operation, false); err != nil || output.String() != "mach-system: imported\n" {
		t.Fatalf("import output %q, %v", output.String(), err)
	}
}

func TestExitCodeForErrorUsesOneContract(t *testing.T) {
	for _, test := range []struct {
		code codes.Code
		want int
	}{
		{codes.InvalidArgument, exitUsage},
		{codes.NotFound, exitNotFound},
		{codes.AlreadyExists, exitConflict},
		{codes.Aborted, exitConflict},
		{codes.FailedPrecondition, exitConflict},
		{codes.Unavailable, exitUnavailable},
		{codes.DeadlineExceeded, exitUnavailable},
		{codes.Unimplemented, exitUnavailable},
		{codes.Internal, exitFailure},
	} {
		if got := exitCodeForError(status.Error(test.code, "fixture")); got != test.want {
			t.Errorf("%s mapped to %d, want %d", test.code, got, test.want)
		}
	}
}

func TestDNSCommands(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "mach-dns-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("MACH_HOME", root)
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "rust-v0.15.0", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Reserve a loopback port for the controller-owned listener.
	reserved, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.LocalAddr().String()
	reserved.Close()
	t.Setenv("MACH_DNS_ADDRESS", address)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan int, 1)
	var daemonOut, daemonErr bytes.Buffer
	go func() { done <- run(ctx, "machd", nil, &daemonOut, &daemonErr) }()
	defer func() {
		cancel()
		if code := <-done; code != 0 {
			t.Errorf("machd exited %d: %s", code, daemonErr.String())
		}
	}()
	if err := waitForController(ctx, root); err != nil {
		t.Fatalf("controller readiness: %v", err)
	}

	machctl := func(args string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := run(ctx, "machctl", strings.Fields(args), &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	expect := func(args string, wantCode int, wantOut, wantErr string) {
		t.Helper()
		code, stdout, stderr := machctl(args)
		if code != wantCode || !strings.Contains(stdout, wantOut) || !strings.Contains(stderr, wantErr) {
			t.Errorf("%s exited %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}

	expect("dns status", 0, "DNS disabled\n", "")
	expect("dns status --json", 0, `{"enabled":false,"reachable":false,"address":"`+address+`"}`, "")
	expect("dns enable --json", exitUsage, "", "Usage:")
	expect("dns disable --json", exitUsage, "", "Usage:")
	expect("dns enable", 0, "DNS enabled\n", "")
	expect("dns status", 0, "DNS enabled (reachable at "+address+")", "")
	expect("dns status --json", 0, `{"enabled":true,"reachable":true,"address":"`+address+`"}`, "")

	// A closed port while policy remains enabled is reported as unavailable.
	closed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddress := closed.Addr().String()
	closed.Close()
	t.Setenv("MACH_DNS_ADDRESS", closedAddress)
	expect("dns status", exitUnavailable, "DNS enabled (unavailable at "+closedAddress+")", "DNS listener unavailable:")
	expect("dns status --json", exitUnavailable, `"reachable":false`, "DNS listener unavailable:")
	t.Setenv("MACH_DNS_ADDRESS", address)

	expect("dns disable", 0, "DNS disabled\n", "")
	expect("dns status", 0, "DNS disabled\n", "")
}
