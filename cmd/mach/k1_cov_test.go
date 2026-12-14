package main

import (
	"bytes"
	"errors"
	"github.com/m0tay/mach/internal/distro"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/logx"
	"github.com/m0tay/mach/internal/tui"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func k1Hermetic(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MACH_HOME", t.TempDir())
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "config"))
}

type k1FailWriter struct{}

func (k1FailWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

type k1ErrorReader struct{}

func (k1ErrorReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

type k1TransferStream struct {
	grpc.ClientStream
	sendErr  error
	closeErr error
	items    []*api.TransferResponse
	err      error
}

func (s *k1TransferStream) Send(*api.TransferRequest) error { return s.sendErr }

func (s *k1TransferStream) CloseSend() error { return s.closeErr }

func (s *k1TransferStream) Recv() (*api.TransferResponse, error) {
	if len(s.items) != 0 {
		item := s.items[0]
		s.items = s.items[1:]
		return item, nil
	}
	if s.err != nil {
		err := s.err
		s.err = nil
		return nil, err
	}
	return nil, io.EOF
}

func TestK1DispatchAndAdminValidation(t *testing.T) {
	k1Hermetic(t)
	for _, tc := range []struct {
		name string
		fn   func(*bytes.Buffer, *bytes.Buffer) int
		code int
		want string
	}{
		{"version", func(out, errOut *bytes.Buffer) int {
			return runWithLogging(t.Context(), "machctl", []string{"version"}, out, errOut, time.Now(), "", "")
		}, 0, "machctl "},
		{"machd usage", func(out, errOut *bytes.Buffer) int {
			return runWithLogging(t.Context(), "machd", []string{"bad"}, out, errOut, time.Now(), "", "")
		}, exitUsage, "Usage: machd"},
		{"mach help", func(out, errOut *bytes.Buffer) int {
			return runWithLogging(t.Context(), "mach", []string{"--help"}, out, errOut, time.Now(), "", "")
		}, 0, "Usage: mach"},
		{"completion", func(out, errOut *bytes.Buffer) int {
			return runAdmin(t.Context(), []string{"__complete", "vm", "create", ""}, out, errOut)
		}, 0, "debian"},
		{"vm run usage", func(out, errOut *bytes.Buffer) int {
			return runAdmin(t.Context(), []string{"vm", "run", "--rm", "debian"}, out, errOut)
		}, exitUsage, "machctl vm run"},
		{"transfer usage", func(out, errOut *bytes.Buffer) int {
			return runAdmin(t.Context(), []string{"vm", "upload", "dev", "relative"}, out, errOut)
		}, exitUsage, "ABSOLUTE_GUEST_PATH"},
		{"relay usage", func(out, errOut *bytes.Buffer) int {
			return runAdmin(t.Context(), []string{"docker", "relay"}, out, errOut)
		}, exitUsage, "MACH_HOME=FIXTURE_DIRECTORY"},
		{"vmnet rejected", func(out, errOut *bytes.Buffer) int {
			return runAdmin(t.Context(), []string{"vm", "create", "debian", "--vmnet"}, out, errOut)
		}, exitUsage, "vmnet"},
		{"controller unavailable", func(out, errOut *bytes.Buffer) int {
			return runAdmin(t.Context(), []string{"vm", "ls"}, out, errOut)
		}, exitUnavailable, "controller not reachable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := tc.fn(&out, &errOut); code != tc.code {
				t.Fatalf("exit=%d want %d; out=%q err=%q", code, tc.code, out.String(), errOut.String())
			}
			if !strings.Contains(out.String()+errOut.String(), tc.want) {
				t.Fatalf("output=%q%q does not contain %q", out.String(), errOut.String(), tc.want)
			}
		})
	}
	var completionOut, completionErr bytes.Buffer
	if code := runAdmin(t.Context(), []string{"__complete", "vm", "stop", ""}, &completionOut, &completionErr); code != 0 || completionOut.Len() != 0 || completionErr.Len() != 0 {
		t.Fatalf("unavailable completion exit=%d out=%q err=%q", code, completionOut.String(), completionErr.String())
	}
	for _, args := range [][]string{
		{"worker-validate", filepath.Join(t.TempDir(), "missing"), "1", "1"},
		{"worker-agent-check", filepath.Join(t.TempDir(), "missing"), "1", "1", "dev"},
		{"worker-ephemeral-check", filepath.Join(t.TempDir(), "missing"), "1", "1", "dev"},
		{"worker-agent-serve-managed", filepath.Join(t.TempDir(), "missing"), "1", "1", "dev", "--vmnet"},
	} {
		var out, errOut bytes.Buffer
		if code := runWithLogging(t.Context(), "machd", args, &out, &errOut, time.Now(), "", ""); code != exitFailure || errOut.Len() == 0 {
			t.Errorf("worker %v exit=%d err=%q", args[0], code, errOut.String())
		}
	}
}

func TestWorkerNetworkArgumentParser(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[1])
	opened := 0
	old := workerNetworkFile
	t.Cleanup(func() { workerNetworkFile = old })
	workerNetworkFile = func() *os.File {
		opened++
		return os.NewFile(uintptr(pair[0]), "network")
	}
	for _, args := range [][]string{
		{"--vmnet", "10.0.0.0/24", "10.0.0.2"},
		{"--share"},
		{"--network", "02:00:00:00:00:01"},
		{"--network", "02:00:00:00:00:01", "big"},
	} {
		if _, err := parseWorkerNetworkArgs(args); err == nil {
			t.Fatalf("parseWorkerNetworkArgs(%q) succeeded", args)
		}
	}
	if opened != 0 {
		t.Fatalf("malformed arguments opened the inherited descriptor %d times", opened)
	}
	network, err := parseWorkerNetworkArgs([]string{"--network", "02:00:00:00:00:01", "1500"})
	if err != nil || network == nil {
		t.Fatalf("network argument = %v, %v", network, err)
	}
	defer network.Close()
	if opened != 1 {
		t.Fatalf("descriptor opened %d times, want 1", opened)
	}
}

func TestK1ContainerArgumentBranches(t *testing.T) {
	k1Hermetic(t)
	var out, errOut bytes.Buffer
	for _, args := range [][]string{{"--bad"}, {"extra"}} {
		out.Reset()
		errOut.Reset()
		if code := runContainerSetup(t.Context(), args, &out, &errOut); code != exitUsage {
			t.Errorf("setup %v exit=%d", args, code)
		}
	}
	for _, args := range [][]string{{}, {"wat"}, {"enable", "--bad"}, {"enable", "extra"}} {
		out.Reset()
		errOut.Reset()
		if code := runContainerDNS(t.Context(), args, &out, &errOut); code != exitUsage {
			t.Errorf("dns %v exit=%d", args, code)
		}
	}
	if code := runContainerDNS(t.Context(), []string{"enable", "--help"}, &out, &errOut); code != 0 {
		t.Fatalf("dns help exit=%d: %s", code, errOut.String())
	}
}

func TestK1CompletionControllerAndFlags(t *testing.T) {
	k1Hermetic(t)
	conn := p2Conn(t, p2RPC{
		machines: []*api.Machine{{Name: "dev", State: "running"}, {Name: "mach-system", System: true}},
		config:   &api.GetConfigResponse{Entries: []*api.ConfigEntry{{Key: "dns.enabled", Value: "true"}}},
	})
	source := controllerCompletionSource{conn: conn}
	machines, err := source.Machines(t.Context())
	if err != nil || len(machines) != 2 || machines[0].Name != "dev" {
		t.Fatalf("machines=%v err=%v", machines, err)
	}
	config, err := source.Config(t.Context())
	if err != nil || len(config) != 1 || config[0].Key != "dns.enabled" {
		t.Fatalf("config=%v err=%v", config, err)
	}
	bad := controllerCompletionSource{conn: p2Conn(t, p2RPC{err: status.Error(codes.Unavailable, "down")})}
	if _, err := bad.Machines(t.Context()); err == nil {
		t.Fatal("machine source error was lost")
	}
	if _, err := bad.Config(t.Context()); err == nil {
		t.Fatal("config source error was lost")
	}

	metadata, ok := commandMetadata([]string{"vm", "create"})
	if !ok || !takesValue(metadata, "--name") || takesValue(metadata, "--isolated") {
		t.Fatal("flag metadata is wrong")
	}
	if got := completeMachctl(t.Context(), source, []string{"vm", "create", "--", ""}); len(got) == 0 {
		t.Fatal("flag completions are empty")
	}
	if got := completeMachctl(t.Context(), source, []string{"vm", "create", "--name", "", ""}); len(got) != len(distro.All()) || got[0].Value != "debian" {
		t.Fatalf("distro completions=%v", got)
	}
	if got := completeMachctl(t.Context(), source, []string{"vm", "stop", ""}); len(got) != 1 || got[0].Value != "dev" {
		t.Fatalf("machine completions=%v", got)
	}
	if got := completeMachctl(t.Context(), source, []string{"config", "get", ""}); len(got) != 1 || got[0].Value != "dns.enabled" {
		t.Fatalf("config completions=%v", got)
	}
	if got := completeMachctl(t.Context(), source, []string{"vm", "export", "dev", filepath.Join(t.TempDir(), "missing", "x")}); got != nil {
		t.Fatalf("missing path completion should be nil, got %v", got)
	}
	if got := positionalIndex(metadata, []string{"--name", "dev", "--", "echo"}); got != 0 {
		t.Fatalf("positional index=%d", got)
	}
}

func TestK1StatusEdges(t *testing.T) {
	k1Hermetic(t)
	t.Setenv("PATH", t.TempDir())
	var out, errOut bytes.Buffer
	if err := printMachines(&k1FailWriter{}, nil); err == nil {
		t.Fatal("machine table swallowed writer error")
	}
	if err := printMachinesHint(t.Context(), &out, &errOut, p2Conn(t, p2RPC{}), nil, true); err != nil {
		t.Fatal(err)
	}
	if got := dockerContextText(t.Context()); !strings.Contains(got, "mach (missing)") {
		t.Fatalf("docker context=%q", got)
	}
	root := t.TempDir()
	machineDir := filepath.Join(root, "machines", "dev")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	machineJSON := `{"id":"dev-id","config":{"name":"dev"},"state":{"state":"running"},"created_at":"2026-12-07T10:00:00Z"}`
	if err := os.WriteFile(filepath.Join(machineDir, "machine.json"), []byte(machineJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDir, "mach-share-users"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := printMachine(&out, root, &api.Machine{Id: "dev-id", Name: "dev", State: "running"}); err != nil || !strings.Contains(out.String(), "share users") || !strings.Contains(out.String(), "2026-12-07") {
		t.Fatalf("machine detail: %v %q", err, out.String())
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("k8s:\n  port: 12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conn := p2Conn(t, p2RPC{
		machines: []*api.Machine{{Name: "off", State: "stopped"}},
		config:   &api.GetConfigResponse{Entries: []*api.ConfigEntry{{Key: "dns.enabled", Value: "false"}}},
	})
	if err := renderDoctor(t.Context(), &out, conn, root, &api.DoctorResponse{MinimumCpus: 1, MaximumCpus: 2, MinimumMemoryBytes: 1, MaximumMemoryBytes: 2}); err != nil {
		t.Fatalf("doctor existing root: %v", err)
	}
	out.Reset()
	if err := renderK3sStatus(t.Context(), &out, conn, root, &api.Engine{State: "stopped", Diagnostic: "off"}); err != nil || !strings.Contains(out.String(), "12345") {
		t.Fatalf("k3s configured port: %v %q", err, out.String())
	}
	out.Reset()
	if err := renderNetworkStatus(t.Context(), &out, &errOut, p2Conn(t, p2RPC{}), root); err != nil || !strings.Contains(out.String(), "none running") {
		t.Fatalf("empty network status: %v %q", err, out.String())
	}
	out.Reset()
	if err := renderContainerStatus(&out, &api.Engine{State: "running"}); err != nil || strings.Contains(out.String(), "CLUSTER") {
		t.Fatalf("empty container status: %v %q", err, out.String())
	}
	if err := renderContainerStatus(&k1FailWriter{}, &api.Engine{}); err == nil {
		t.Fatal("container status swallowed writer error")
	}
}

func TestK1LogStreamErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runMachineLogs(t.Context(), p4LogClient{stream: &p4LogStream{items: []*api.StreamMachineLogsResponse{{Data: []byte("x")}}}}, adminCommand{}, k1FailWriter{}, &errOut); code != exitFailure {
		t.Fatalf("machine writer error exit=%d", code)
	}
	if code := runMachineLogs(t.Context(), p4LogClient{err: status.Error(codes.Unavailable, "down")}, adminCommand{}, &out, &errOut); code != exitUnavailable {
		t.Fatalf("machine connect error exit=%d", code)
	}
	if code := runSystemLogs(t.Context(), p4SystemClient{stream: &p4EventStream{items: []*api.WatchEventsResponse{{Sequence: 1, Kind: "vm"}}}}, adminCommand{}, k1FailWriter{}, &errOut); code != exitFailure {
		t.Fatalf("system writer error exit=%d", code)
	}
	if code := runSystemLogs(t.Context(), p4SystemClient{err: status.Error(codes.NotFound, "gone")}, adminCommand{}, &out, &errOut); code != exitNotFound {
		t.Fatalf("system connect error exit=%d", code)
	}

	root := t.TempDir()
	if err := os.MkdirAll(logx.Dir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	data := strings.Join([]string{
		`{"time":"2020-01-01T00:00:00Z","level":"INFO","request_id":"old","msg":"old"}`,
		`not json`,
		`{"time":"2026-12-07T10:00:00Z","level":"ERROR","request_id":"keep","msg":"keep"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logx.Dir(root), logx.ClientFile), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readLogFiles(root, adminCommand{file: "client", level: "error", request: "keep", json: true})
	if err != nil || !strings.Contains(got, `"msg":"keep"`) || strings.Contains(got, "old") {
		t.Fatalf("filtered logs=%q err=%v", got, err)
	}
}

func TestK1TransferFailureBranches(t *testing.T) {
	for _, tc := range []struct {
		name   string
		start  *api.TransferStart
		input  io.Reader
		out    io.Writer
		stream *k1TransferStream
		want   string
	}{
		{"send", &api.TransferStart{Upload: true}, strings.NewReader("x"), io.Discard, &k1TransferStream{sendErr: errors.New("send")}, "send"},
		{"read", &api.TransferStart{Upload: true}, k1ErrorReader{}, io.Discard, &k1TransferStream{}, "read failed"},
		{"closed", &api.TransferStart{}, strings.NewReader(""), io.Discard, &k1TransferStream{closeErr: errors.New("close")}, "close"},
		{"recv", &api.TransferStart{}, strings.NewReader(""), io.Discard, &k1TransferStream{err: errors.New("recv")}, "recv"},
		{"write", &api.TransferStart{}, strings.NewReader(""), k1FailWriter{}, &k1TransferStream{items: []*api.TransferResponse{{Data: []byte("x")}}}, "write failed"},
		{"short write", &api.TransferStart{}, strings.NewReader(""), k1ShortWriter{}, &k1TransferStream{items: []*api.TransferResponse{{Data: []byte("x")}}}, "short write"},
		{"eof send", &api.TransferStart{Upload: true}, strings.NewReader(""), io.Discard, &k1TransferStream{sendErr: io.EOF}, "transfer closed before all input was sent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := transferGuestFile(t.Context(), p4TransferClient{stream: tc.stream}, tc.start, tc.input, tc.out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v want %q", err, tc.want)
			}
		})
	}
	k1Hermetic(t)
	var out, errOut bytes.Buffer
	if code := runVMTransfer(t.Context(), []string{"vm", "upload", "dev", "relative"}, strings.NewReader("x"), &out, &errOut); code != exitUsage {
		t.Fatalf("relative transfer exit=%d", code)
	}
	if code := runVMTransfer(t.Context(), []string{"vm", "upload", "dev", "/guest/file"}, strings.NewReader("x"), &out, &errOut); code != exitUnavailable {
		t.Fatalf("unavailable transfer exit=%d", code)
	}
	if got := fdSocketPath("/tmp/root"); got != "/tmp/root/run/machd-fd.sock" {
		t.Fatal(got)
	}
	if fdSocketOwnedByCurrentUser(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("missing fd socket reported as owned")
	}
}

type k1ShortWriter struct{}

func (k1ShortWriter) Write([]byte) (int, error) { return 0, nil }

func TestK1TUIActionExecutables(t *testing.T) {
	k1Hermetic(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	docker := dockerShellAction("docker", "docker", func(row tui.Row) []string { return []string{"exec", row.ID} })
	if docker.Interactive == nil || docker.Run != nil {
		t.Fatalf("docker action=%#v", docker)
	}
	if got := docker.Interactive(tui.Row{ID: "c"}).Args; !strings.HasSuffix(got[0], "/docker") || !strings.Contains(strings.Join(got, " "), "exec c") {
		t.Fatalf("docker args=%v", got)
	}
	kubectl := kubectlShellAction("pod")
	if kubectl.Interactive == nil || kubectl.Run != nil {
		t.Fatalf("kubectl action=%#v", kubectl)
	}
	if got := kubectl.Interactive(tui.Row{ID: "ns/pod"}).Args; !strings.Contains(strings.Join(got, " "), "--context mach exec -it -n ns pod -- sh") {
		t.Fatalf("kubectl args=%v", got)
	}
}
