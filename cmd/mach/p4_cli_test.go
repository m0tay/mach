package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type p4LogClient struct {
	api.MachineServiceClient
	stream grpc.ServerStreamingClient[api.StreamMachineLogsResponse]
	err    error
}

func (c p4LogClient) StreamMachineLogs(context.Context, *api.StreamMachineLogsRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[api.StreamMachineLogsResponse], error) {
	return c.stream, c.err
}

type p4LogStream struct {
	grpc.ClientStream
	items []*api.StreamMachineLogsResponse
	errs  []error
}

func (s *p4LogStream) Recv() (*api.StreamMachineLogsResponse, error) {
	if len(s.items) != 0 {
		item := s.items[0]
		s.items = s.items[1:]
		return item, nil
	}
	if len(s.errs) != 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		return nil, err
	}
	return nil, io.EOF
}

type p4SystemClient struct {
	api.SystemServiceClient
	stream grpc.ServerStreamingClient[api.WatchEventsResponse]
	err    error
}

type p4EventStream struct {
	grpc.ClientStream
	items []*api.WatchEventsResponse
	errs  []error
}

func (s *p4EventStream) Recv() (*api.WatchEventsResponse, error) {
	if len(s.items) != 0 {
		item := s.items[0]
		s.items = s.items[1:]
		return item, nil
	}
	if len(s.errs) != 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		return nil, err
	}
	return nil, io.EOF
}

func (c p4SystemClient) WatchEvents(context.Context, *api.WatchEventsRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[api.WatchEventsResponse], error) {
	return c.stream, c.err
}

type p4TransferStream struct {
	grpc.ClientStream
	sent  []*api.TransferRequest
	items []*api.TransferResponse
	err   error
}

func (s *p4TransferStream) Send(v *api.TransferRequest) error {
	s.sent = append(s.sent, v)
	return s.err
}
func (s *p4TransferStream) Recv() (*api.TransferResponse, error) {
	if len(s.items) == 0 {
		return nil, io.EOF
	}
	v := s.items[0]
	s.items = s.items[1:]
	return v, nil
}
func (s *p4TransferStream) CloseSend() error { return s.err }

type p4TransferClient struct {
	api.MachineServiceClient
	stream grpc.BidiStreamingClient[api.TransferRequest, api.TransferResponse]
	err    error
}

func (c p4TransferClient) Transfer(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[api.TransferRequest, api.TransferResponse], error) {
	return c.stream, c.err
}

func TestP4LogAndPortalHelpers(t *testing.T) {
	for _, test := range []struct {
		name string
		args adminCommand
		want string
	}{
		{"json", adminCommand{json: true, lines: 1}, `{"time":"2020-01-01T00:00:00Z","level":"INFO","msg":"ok"}` + "\n"},
		{"since", adminCommand{since: time.Hour, lines: 10}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "logs")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			old := `{"time":"2019-01-01T00:00:00Z","level":"INFO","msg":"old"}` + "\n"
			now := `{"time":"2020-01-01T00:00:00Z","level":"INFO","msg":"ok"}` + "\n"
			if test.name == "since" {
				now = old
			}
			if err := os.WriteFile(filepath.Join(dir, "machd.log"), []byte(now), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readLogFiles(root, test.args)
			if err != nil {
				t.Fatal(err)
			}
			if test.name == "json" && got != test.want {
				t.Fatalf("got %q", got)
			}
			if test.name == "since" && got != "" {
				t.Fatalf("got %q", got)
			}
		})
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "logs", "machd.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := readLogFiles(root, adminCommand{file: "controller"}); err == nil {
		t.Fatal("directory log was accepted")
	}
	if got := levelColor("DEBUG"); !strings.Contains(got, "DEBUG") {
		t.Fatal(got)
	}
	if got := formatLogLine(`{"time":"2020-01-01T00:00:00Z","level":"WARNING","msg":"m","x":3}`, fileLogLine{Time: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), Level: "WARNING", Message: "m"}, false); !strings.Contains(got, "WARN") || !strings.Contains(got, "x=3") {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if code := runFileLogs(ctx, t.TempDir(), adminCommand{follow: true, lines: 1}, &out, io.Discard); code != 0 {
		t.Fatal(code)
	}
	for _, test := range []struct {
		args []string
		want string
		err  string
	}{
		{[]string{"-m", "dev", "echo", "hi"}, "echo", ""},
		{[]string{"--", "-dash"}, "-dash", ""},
		{[]string{"-e", "MISSING"}, "", "environment variable MISSING is unset"},
		{[]string{"-e", "=bad"}, "", "nonempty environment"},
		{[]string{"-x"}, "", "unknown option"},
	} {
		got, err := parsePortal(test.args, "/Users/me", func(string) (string, bool) { return "", false })
		if test.err != "" {
			if err == nil || !strings.Contains(err.Error(), test.err) {
				t.Fatalf("parse %v: %v", test.args, err)
			}
		} else if err != nil || len(got.GetArguments()) == 0 || got.GetArguments()[0] != test.want {
			t.Fatalf("parse %v: %#v %v", test.args, got, err)
		}
	}
	if got, err := parsePortal([]string{"-C", "/tmp", "cmd"}, "/Users/me", nil); err != nil || got.GetWorkingDirectoryOptional() || got.GetWorkingDirectory() != "/tmp" {
		t.Fatalf("cwd=%v %v", got, err)
	}
	var sent []*api.ExecRequest
	if err := streamPortalInput(strings.NewReader("x"), func(v *api.ExecRequest) error { sent = append(sent, v); return nil }); err != nil || len(sent) != 2 || !sent[1].GetStdinEof() {
		t.Fatalf("input=%v sent=%d", err, len(sent))
	}
	if err := streamPortalInput(strings.NewReader("x"), func(*api.ExecRequest) error { return errors.New("send") }); err == nil {
		t.Fatal("input send error lost")
	}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGWINCH, syscall.SIGUSR1} {
		_ = portalSignal(sig, false, -1)
	}
}

func TestP4MachineAndSystemLogStreams(t *testing.T) {
	for _, test := range []struct {
		name     string
		client   interface{}
		json     bool
		wantCode int
		want     string
	}{
		{"machine", p4LogClient{stream: &p4LogStream{items: []*api.StreamMachineLogsResponse{{Data: []byte("x\n")}}}}, false, 0, "x\n"},
		{"machine-json", p4LogClient{stream: &p4LogStream{items: []*api.StreamMachineLogsResponse{{Data: []byte("x")}}}}, true, 0, `"data":"eA=="`},
		{"machine-error", p4LogClient{stream: &p4LogStream{errs: []error{status.Error(codes.Internal, "bad")}}}, false, exitFailure, "bad"},
		{"system", p4SystemClient{stream: &p4EventStream{items: []*api.WatchEventsResponse{{Sequence: 1, Kind: "vm", Message: "ok"}}}}, false, 0, "vm"},
		{"system-json", p4SystemClient{stream: &p4EventStream{items: []*api.WatchEventsResponse{{Sequence: 1, Kind: "vm"}}}}, true, 0, `"kind":"vm"`},
		{"system-error", p4SystemClient{stream: &p4EventStream{errs: []error{status.Error(codes.Internal, "bad")}}}, false, exitFailure, "bad"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			var code int
			switch client := test.client.(type) {
			case p4LogClient:
				code = runMachineLogs(t.Context(), client, adminCommand{json: test.json}, &stdout, &stderr)
			case p4SystemClient:
				code = runSystemLogs(t.Context(), client, adminCommand{json: test.json}, &stdout, &stderr)
			}
			if code != test.wantCode || !strings.Contains(stdout.String()+stderr.String(), test.want) {
				t.Fatalf("code=%d out=%q err=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestP4CompletionEdges(t *testing.T) {
	if got := completeMachctl(t.Context(), nil, []string{"unknown", ""}); len(got) != 0 {
		t.Fatalf("unknown=%v", got)
	}
	if got := completeMachctl(t.Context(), nil, []string{"help", "vm", ""}); got != nil {
		t.Fatalf("help args=%v", got)
	}
	if got := positionalCompletions(t.Context(), nil, "MACHINE", ""); got != nil {
		t.Fatal(got)
	}
	if got := positionalCompletions(t.Context(), p4CompletionSource{err: errors.New("no")}, "KEY", ""); got != nil {
		t.Fatal(got)
	}
	dir := t.TempDir()
	if got := pathCompletions(filepath.Join(dir, "missing", "x")); got != nil {
		t.Fatal(got)
	}
	if !completionNeedsSource([]string{"vm", "stop", ""}) || completionNeedsSource([]string{"vm", "stop", "--"}) {
		t.Fatal("source detection")
	}
	if positionalIndex(adminCommandMetadataForP4(), []string{"--name", "x", "--", "arg"}) != 0 {
		t.Fatal("-- handling")
	}
	if got := machctlUsage([]string{"unknown", "verb", "x"}); got != "" {
		t.Fatal(got)
	}
}

type p4CompletionSource struct{ err error }

func (p4CompletionSource) Machines(context.Context) ([]completionMachine, error) {
	return nil, errors.New("no")
}
func (p4CompletionSource) Config(context.Context) ([]completionConfigEntry, error) {
	return nil, errors.New("no")
}
func adminCommandMetadataForP4() adminCommandMetadata {
	return adminCommandMetadata{usage: "vm create DISTRO [--name NAME]"}
}

func TestP4TransferAndStreamInput(t *testing.T) {
	stream := &p4TransferStream{}
	if err := sendGuestFile(stream, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if len(stream.sent) != 1 || !bytes.Equal(stream.sent[0].GetData(), []byte("abc")) {
		t.Fatalf("sent=%v", stream.sent)
	}
	stream = &p4TransferStream{err: errors.New("send")}
	if err := sendGuestFile(stream, strings.NewReader("abc")); err == nil {
		t.Fatal("send error lost")
	}
	for _, test := range []struct {
		name   string
		client api.MachineServiceClient
		start  *api.TransferStart
		want   string
	}{
		{"download", p4TransferClient{stream: &p4TransferStream{items: []*api.TransferResponse{{Data: []byte("abc")}}}}, &api.TransferStart{}, "abc"},
		{"upload-response", p4TransferClient{stream: &p4TransferStream{items: []*api.TransferResponse{{Data: []byte("x")}}}}, &api.TransferStart{Upload: true}, "unexpected upload response"},
		{"connect-error", p4TransferClient{err: status.Error(codes.Unavailable, "down")}, &api.TransferStart{}, "down"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			err := transferGuestFile(t.Context(), test.client, test.start, strings.NewReader("abc"), &out)
			if test.name == "download" && err != nil {
				t.Fatalf("err=%v out=%q", err, out.String())
			}
			if test.name != "download" && !strings.Contains(errStringP4(err), test.want) {
				t.Fatalf("err=%v out=%q", err, out.String())
			}
			if test.name == "download" && out.String() != "abc" {
				t.Fatal(out.String())
			}
		})
	}
}
func errStringP4(err error) string {
	if err == nil {
		return ""
	}
	return status.Convert(err).Message()
}

func TestP4PureTUIHelpers(t *testing.T) {
	for _, test := range []struct {
		text  string
		lines int
		want  string
	}{{"a\nb\nc\n", 1, "c\n"}, {"a\nb\n", 0, ""}, {"a\n", 5, "a\n"}} {
		if got := lastLines(test.text, test.lines); got != test.want {
			t.Errorf("lastLines=%q", got)
		}
	}
	old := tuiExecutable
	t.Cleanup(func() { tuiExecutable = old })
	tuiExecutable = func() (string, error) { return "/tmp/mach", nil }
	t.Setenv("PATH", t.TempDir())
	if got := machctlPath(); got != "/tmp/mach" {
		t.Fatal(got)
	}
	if got := (controllerBackend{}).ShellCommand("x").Args; len(got) != 3 {
		t.Fatal(got)
	}
	if got := tuiShell(nil); len(got.Groups) == 0 || got.Complete == nil || got.Usage == nil || got.Command == nil {
		t.Fatal("incomplete shell")
	}
	_ = tui.Completion{}
}
