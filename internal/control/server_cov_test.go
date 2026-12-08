package control

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type u7EventStream struct {
	ctx    context.Context
	events []*api.WatchEventsResponse
	logs   [][]byte
	err    error
}

func (s *u7EventStream) SetHeader(metadata.MD) error  { return nil }
func (s *u7EventStream) SendHeader(metadata.MD) error { return nil }
func (s *u7EventStream) SetTrailer(metadata.MD)       {}
func (s *u7EventStream) Context() context.Context     { return s.ctx }
func (s *u7EventStream) SendMsg(any) error            { return nil }
func (s *u7EventStream) RecvMsg(any) error            { return io.EOF }
func (s *u7EventStream) Send(event *api.WatchEventsResponse) error {
	s.events = append(s.events, event)
	return s.err
}
func (s *u7EventStream) SendLog(log *api.StreamMachineLogsResponse) error {
	s.logs = append(s.logs, append([]byte(nil), log.GetData()...))
	return s.err
}

type u7LogStream struct {
	u7EventStream
}

func (s *u7LogStream) Send(log *api.StreamMachineLogsResponse) error { return s.SendLog(log) }

func u7WriteMachine(t *testing.T, root, name, id string, system bool) string {
	t.Helper()
	dir := filepath.Join(root, "machines", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"id":"` + id + `","config":{"name":"` + name + `","distro":"debian","arch":"arm64","cpus":2,"memory_mb":1024,"disk_gb":8,"is_system":` + func() string {
		if system {
			return "true"
		}
		return "false"
	}() + `},"state":{"state":"Stopped"}}`
	if err := os.WriteFile(filepath.Join(dir, "machine.json"), []byte(descriptor), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func u7NewServerState(t *testing.T) (*server, string) {
	t.Helper()
	root := t.TempDir()
	u7WriteMachine(t, root, "debian", "fixture", false)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("default_machine: debian\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &server{root: root}, root
}

func TestU7ConfigSettingMatrix(t *testing.T) {
	tests := []struct {
		key, value string
		code       codes.Code
	}{
		{"rosetta", "true", codes.OK}, {"rosetta", "false", codes.OK}, {"restore_vms", "true", codes.OK},
		{"dns.enabled", "true", codes.OK}, {"default_cpus", "1", codes.OK},
		{"default_memory_mib", "1", codes.OK}, {"default_disk_gib", "1", codes.OK},
		{"boot_concurrency", "1", codes.OK},
		{"unknown", "1", codes.NotFound}, {"rosetta", "yes", codes.InvalidArgument}, {"restore_vms", "yes", codes.InvalidArgument},
		{"dns.enabled", "1", codes.InvalidArgument}, {"default_cpus", "0", codes.InvalidArgument},
		{"default_memory_mib", "18446744073709551615", codes.InvalidArgument},
		{"default_disk_gib", "9223372036854775808", codes.InvalidArgument},
		{"boot_concurrency", "17", codes.InvalidArgument},
	}
	for _, test := range tests {
		t.Run(test.key+"/"+test.value, func(t *testing.T) {
			got, err := parseConfigSetting(test.key, test.value)
			if status.Code(err) != test.code {
				t.Fatalf("parse returned %v, want %v (%v)", err, test.code, got)
			}
		})
	}
}

func TestU7ConfigGetListAndMissingKey(t *testing.T) {
	s, _ := u7NewServerState(t)
	all, err := s.GetConfig(t.Context(), &api.GetConfigRequest{})
	if err != nil || len(all.GetEntries()) != 7 {
		t.Fatalf("config list = %v, %v", all, err)
	}
	for _, entry := range all.GetEntries() {
		one, err := s.GetConfig(t.Context(), &api.GetConfigRequest{Key: entry.GetKey()})
		if err != nil || len(one.GetEntries()) != 1 || one.GetEntries()[0].GetValue() != entry.GetValue() {
			t.Fatalf("config %q = %v, %v", entry.GetKey(), one, err)
		}
	}
	if _, err := s.GetConfig(t.Context(), &api.GetConfigRequest{Key: "nope"}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing config error = %v", err)
	}
}

func TestU7ServerMachineAndStatusRPCs(t *testing.T) {
	s, root := u7NewServerState(t)
	statusResponse, err := s.Status(t.Context(), &api.StatusRequest{})
	if err != nil || statusResponse.GetState() != "ready" || statusResponse.GetSocketPath() != SocketPath(root) {
		t.Fatalf("status = %v, %v", statusResponse, err)
	}
	got, err := s.GetMachine(t.Context(), &api.GetMachineRequest{})
	if err != nil || got.GetMachine().GetName() != "debian" || got.GetMachine().GetState() != "stopped" {
		t.Fatalf("default machine = %v, %v", got, err)
	}
	byID, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "FIXTURE"})
	if err != nil || byID.GetMachine().GetId() != "fixture" {
		t.Fatalf("machine by id = %v, %v", byID, err)
	}
	list, err := s.ListMachines(t.Context(), &api.ListMachinesRequest{})
	if err != nil || len(list.GetMachines()) != 1 || !list.GetMachines()[0].GetDefaultMachine() {
		t.Fatalf("machine list = %v, %v", list, err)
	}
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing machine error = %v", err)
	}
	if err := os.Remove(filepath.Join(root, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{}); status.Code(err) != codes.NotFound {
		t.Fatalf("no default error = %v", err)
	}
}

func TestU7WatchEventsSnapshotCursorsAndCancellation(t *testing.T) {
	s := &server{}
	s.events.publish("one", "fixture", "", timestamppb.Now())
	s.events.publish("two", "fixture", "message", timestamppb.Now())
	stream := &u7EventStream{ctx: context.Background()}
	if err := s.WatchEvents(&api.WatchEventsRequest{Snapshot: true}, stream); err != nil || len(stream.events) != 2 {
		t.Fatalf("event snapshot = %v, %v", stream.events, err)
	}
	if stream.events[1].GetMessage() != "message" {
		t.Fatalf("event message = %q", stream.events[1].GetMessage())
	}
	if err := s.WatchEvents(&api.WatchEventsRequest{Snapshot: true, AfterSequence: 9}, &u7EventStream{ctx: context.Background()}); status.Code(err) != codes.OutOfRange {
		t.Fatalf("bad cursor error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.WatchEvents(&api.WatchEventsRequest{AfterSequence: 2}, &u7EventStream{ctx: ctx}); !errors.Is(err, context.Canceled) {
		t.Fatalf("watch cancellation = %v", err)
	}
}

func TestU7LogsWorkerConsolePreviousAndFollow(t *testing.T) {
	s, root := u7NewServerState(t)
	dir := filepath.Join(root, "machines", "debian")
	if err := os.WriteFile(filepath.Join(dir, "console.log"), []byte("current"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "console.log.1"), []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(root, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	workerPath := filepath.Join(run, workerLogPrefix("fixture")+"001.log")
	if err := os.WriteFile(workerPath, []byte("worker"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		req  *api.StreamMachineLogsRequest
		want string
	}{
		{"worker", &api.StreamMachineLogsRequest{Name: "debian"}, "worker"},
		{"console", &api.StreamMachineLogsRequest{Name: "debian", Console: true}, "current"},
		{"previous", &api.StreamMachineLogsRequest{Name: "debian", Previous: true}, "previous"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream := &u7LogStream{u7EventStream: u7EventStream{ctx: context.Background()}}
			if err := s.StreamMachineLogs(test.req, stream); err != nil {
				t.Fatal(err)
			}
			if string(bytesJoinU7(stream.logs)) != test.want {
				t.Fatalf("log = %q, want %q", bytesJoinU7(stream.logs), test.want)
			}
		})
	}
	if err := s.StreamMachineLogs(&api.StreamMachineLogsRequest{Name: "debian", Previous: true, Follow: true}, &u7LogStream{u7EventStream: u7EventStream{ctx: context.Background()}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("previous follow error = %v", err)
	}
	if err := s.StreamMachineLogs(&api.StreamMachineLogsRequest{Name: "debian", Console: true}, &u7LogStream{u7EventStream: u7EventStream{ctx: context.Background()}}); err != nil {
		t.Fatal(err)
	}
	if err := s.StreamMachineLogs(&api.StreamMachineLogsRequest{Name: "missing"}, &u7LogStream{u7EventStream: u7EventStream{ctx: context.Background()}}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing log machine error = %v", err)
	}
}

func bytesJoinU7(parts [][]byte) []byte {
	var result []byte
	for _, part := range parts {
		result = append(result, part...)
	}
	return result
}

func TestU7LogErrorsAndFollowCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stream := &u7LogStream{u7EventStream: u7EventStream{ctx: ctx}}
	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, []byte("tail"), 0o600); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := streamFile(path, "worker log", true, stream); err != nil {
		t.Fatalf("follow cancellation = %v", err)
	}
	for _, test := range []struct {
		path string
		code codes.Code
	}{
		{filepath.Join(t.TempDir(), "missing"), codes.NotFound},
		{t.TempDir(), codes.FailedPrecondition},
	} {
		if err := streamFile(test.path, "worker log", false, &u7LogStream{u7EventStream: u7EventStream{ctx: context.Background()}}); status.Code(err) != test.code {
			t.Errorf("stream %q error = %v", test.path, err)
		}
	}
}

func TestU7EphemeralAndLaunchdErrorBranches(t *testing.T) {
	s := &server{root: t.TempDir()}
	if _, _, err := s.ephemeralClientOnce(context.Background(), "debian"); status.Code(err) != codes.Unavailable {
		t.Fatalf("non-native ephemeral error = %v", err)
	}
	s.nativeWorkers = true
	s.ephemeral = make(chan struct{}, 1)
	if err := os.MkdirAll(filepath.Join(s.root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ephemeralClientOnce(context.Background(), "unknown"); status.Code(err) != codes.NotFound {
		t.Fatalf("missing ephemeral template error = %v", err)
	}
	if err := ChangeLaunchAgents(context.Background(), s.root, "invalid"); err == nil || !strings.Contains(err.Error(), "unknown launchd action") {
		t.Fatalf("unknown launchd action = %v", err)
	}
	if err := changeLaunchAgent(context.Background(), s.root, "install", controllerLaunchAgent); err == nil {
		t.Fatal("launchd install unexpectedly succeeded without a packaged binary")
	}
}

func TestU7DeadlineAndUtilityBranches(t *testing.T) {
	if errorString(nil) != "clean shutdown" || errorString(errors.New("stop")) != "stop" {
		t.Fatal("errorString mismatch")
	}
	next := func(context.Context, any) (any, error) { return "ok", nil }
	if _, err := requireDeadline(context.Background(), nil, nil, next); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing deadline error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if value, err := requireDeadline(ctx, nil, nil, next); err != nil || value != "ok" {
		t.Fatalf("deadline pass = %v, %v", value, err)
	}
}

var _ grpc.ServerStreamingServer[api.WatchEventsResponse] = (*u7EventStream)(nil)
