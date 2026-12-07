package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
	"github.com/m0tay/mach/internal/logx"
)

type u4ErrorWriter struct{}

func (u4ErrorWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

type u4CompletionSource struct {
	machines []completionMachine
	config   []completionConfigEntry
	err      error
}

func (s u4CompletionSource) Machines(context.Context) ([]completionMachine, error) {
	return s.machines, s.err
}
func (s u4CompletionSource) Config(context.Context) ([]completionConfigEntry, error) {
	return s.config, s.err
}

func TestU4PortalParsingAndInput(t *testing.T) {
	lookup := func(key string) (string, bool) { return "value", key == "SET" }
	tests := []struct {
		name string
		args []string
		cwd  string
		want string
		err  bool
	}{
		{"users root", nil, "/Users", "/Users", false},
		{"users child", nil, "/Users/a", "/Users/a", false},
		{"other cwd", nil, "/tmp", "", false},
		{"delimiter", []string{"--", "-guest"}, "/tmp", "-guest", false},
		{"missing value", []string{"-m"}, "/tmp", "", true},
		{"empty value", []string{"-u", ""}, "/tmp", "", true},
		{"unknown", []string{"-x"}, "/tmp", "", true},
		{"empty env key", []string{"-e", "=x"}, "/tmp", "", true},
		{"unset env", []string{"-e", "MISSING"}, "/tmp", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePortal(tt.args, tt.cwd, lookup)
			if (err != nil) != tt.err {
				t.Fatalf("err=%v", err)
			}
			if err == nil && len(tt.args) > 0 && tt.want != "" && (len(got.GetArguments()) == 0 || got.GetArguments()[0] != tt.want) {
				t.Fatalf("args=%v", got.GetArguments())
			}
			if err == nil && tt.args == nil && tt.want != "" && got.GetWorkingDirectory() != tt.want {
				t.Fatalf("cwd=%q", got.GetWorkingDirectory())
			}
		})
	}
	var sent []*api.ExecRequest
	err := streamPortalInput(strings.NewReader("abc"), func(r *api.ExecRequest) error { sent = append(sent, r); return nil })
	if err != nil || len(sent) != 2 || string(sent[0].GetStdin()) != "abc" || !sent[1].GetStdinEof() {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
	wantErr := errors.New("send failed")
	if err := streamPortalInput(strings.NewReader("x"), func(*api.ExecRequest) error { return wantErr }); !errors.Is(err, wantErr) {
		t.Fatalf("input error=%v", err)
	}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		if portalSignal(sig, false, -1).GetSignal() == api.ExecSignal_EXEC_SIGNAL_UNSPECIFIED {
			t.Fatalf("signal %v unmapped", sig)
		}
	}
	if portalSignal(syscall.SIGUSR1, false, -1) != nil {
		t.Fatal("unknown signal mapped")
	}
}

func TestU4CompletionBranches(t *testing.T) {
	src := u4CompletionSource{
		machines: []completionMachine{{Name: "dev", State: "running"}, {Name: "mach-system", System: true}},
		config:   []completionConfigEntry{{Key: "dns.enabled", Value: "true"}},
	}
	for _, args := range [][]string{{"vm", "create", ""}, {"vm", "stop", ""}, {"config", "get", ""}, {"vm", "create", "--image", ""}} {
		if got := completeMachctl(t.Context(), src, args); got == nil {
			t.Errorf("no completions for %v", args)
		}
	}
	if got := positionalCompletions(t.Context(), nil, "MACHINE", ""); got != nil {
		t.Fatal("nil source returned machines")
	}
	if got := positionalCompletions(t.Context(), u4CompletionSource{err: errors.New("source")}, "KEY", ""); got != nil {
		t.Fatal("source error returned values")
	}
	if got := positionalCompletions(t.Context(), src, "FOO|BAR", "B"); len(got) != 1 || got[0].Value != "BAR" {
		t.Fatalf("enum=%v", got)
	}
	if got := positionalCompletions(t.Context(), src, "", ""); got != nil {
		t.Fatal("unknown placeholder")
	}
	if got := completeMachctl(t.Context(), src, []string{"nope", ""}); len(got) != 0 {
		t.Fatal("unknown group completed")
	}
	if got := completeMachctl(t.Context(), src, []string{"help", "vm", ""}); got != nil {
		t.Fatal("help verb completed")
	}
	if !completionNeedsSource([]string{"vm", "stop", ""}) || completionNeedsSource([]string{"vm", "stop", "--"}) {
		t.Fatal("completion source detection")
	}
	if positionalPlaceholder(publicAdminCommands[0], 99) != "" || min(4, 2) != 2 || min(2, 4) != 2 {
		t.Fatal("small helpers")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alpha"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "adir"), 0700); err != nil {
		t.Fatal(err)
	}
	got := pathCompletions(filepath.Join(dir, "a"))
	if len(got) != 2 || !strings.HasSuffix(got[1].Value, string(os.PathSeparator)) && !strings.HasSuffix(got[0].Value, string(os.PathSeparator)) {
		t.Fatalf("paths=%v", got)
	}
	if pathCompletions(filepath.Join(dir, "missing", "x")) != nil {
		t.Fatal("missing path completed")
	}
	if !acceptsJSON("vm ls") || acceptsJSON("vm start") || acceptsJSON("docker start") {
		t.Fatal("json policy")
	}
}

func TestU4LogsAndBundleErrors(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(logx.Dir(root), 0700); err != nil {
		t.Fatal(err)
	}
	line := `{"time":"2026-12-07T10:00:00Z","level":"WARNING","component":"c","msg":"m","request_id":"r","n":2}` + "\n"
	if err := os.WriteFile(filepath.Join(logx.Dir(root), logx.ClientFile), []byte(line+line), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"client", "stderr", "other"} {
		if fileName(name) == "" {
			t.Fatal(name)
		}
	}
	for _, level := range []string{"debug", "info", "warn", "warning", "error", "bad"} {
		_ = parseSlogLevel(level)
	}
	if !slogLevelValid("warning") || slogLevelValid("trace") {
		t.Fatal("levels")
	}
	if got := trimLogLines("a\nb", 1); got != "b" || trimLogLines("a\n", 0) != "a\n" {
		t.Fatal("trim")
	}
	if got := formatLogLine(line, fileLogLine{Time: time.Unix(0, 0), Level: "WARNING", Component: "c", RequestID: "r", Message: "m"}, true); !strings.Contains(got, "WARN") || !strings.Contains(got, "n=2") {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out, errOut bytes.Buffer
	old := bundleRunner
	t.Cleanup(func() { bundleRunner = old })
	bundleRunner = func(context.Context, string, string) ([]byte, error) { return nil, errors.New("fake bundle error") }
	badRoot := filepath.Join(root, "bad")
	if err := os.MkdirAll(filepath.Join(logx.Dir(badRoot), logx.ControllerFile), 0700); err != nil {
		t.Fatal(err)
	}
	if code := runFileLogs(ctx, badRoot, adminCommand{file: "controller"}, &out, &errOut); code != exitFailure {
		t.Fatalf("missing logs code=%d", code)
	}
	if code := runSystemBundle(t.Context(), filepath.Join(root, "missing"), filepath.Join(root, "b.tar.gz"), &out, &errOut); code != 0 {
		t.Fatalf("missing bundle code=%d err=%s", code, errOut.String())
	}
	if code := runSystemBundle(t.Context(), root, filepath.Join(root, "no", "b.tar.gz"), &out, &errOut); code != exitFailure {
		t.Fatal("uncreatable bundle succeeded")
	}
	destination := filepath.Join(root, "error.tar.gz")
	if code := runSystemBundle(t.Context(), root, destination, &out, &errOut); code != 0 {
		t.Fatalf("bundle error output code=%d", code)
	}
	f, err := os.Open(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	seen := false
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if h.Name == "version.txt" {
			seen = true
		}
	}
	if !seen {
		t.Fatal("bundle missing fallback output")
	}
}

func TestU4RenderHelpOutput(t *testing.T) {
	var out bytes.Buffer
	if err := tableFor(&out, []string{"STATE", "RESULT"}, [][]string{{"running", "ok"}, {"", "fail"}}, styler{on: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "running") {
		t.Fatal(out.String())
	}
	if err := blockFor(&u4ErrorWriter{}, styler{}, field{"x", "y"}); err == nil {
		t.Fatal("block swallowed write error")
	}
	for _, n := range []uint64{0, 1024, 1024 * 1024, 1024 * 1024 * 1024} {
		if humanBytes(n) == "" {
			t.Fatal(n)
		}
	}
	if yesNo(true) != "yes" || yesNo(false) != "no" || dockerSocket("/x") != "/x/run/docker.sock" {
		t.Fatal("simple render helpers")
	}
	for _, args := range [][]string{{"help"}, {"help", "vm"}, {"vm", "--help"}, {"vm", "create", "--help"}, {"help", "unknown"}, {"vm", "unknown"}} {
		_, _ = adminCommandHelpFor(args, styler{on: true})
	}
	for _, args := range [][]string{nil, {"unknown"}, {"vm"}, {"vm", "create"}, {"vm", "wat"}, {"version", "x"}} {
		if adminArgsProblem(args) == "" {
			t.Fatalf("empty problem %v", args)
		}
	}
	if !strings.Contains(adminUsageFor(styler{on: true}), "Usage:") || formatUsage(nil, false) != "" {
		t.Fatal("help output")
	}
	for _, err := range []error{errors.New("plain"), syscall.ECONNREFUSED} {
		_ = adminErrorMessage("vm ls", "/tmp/root", err)
	}
	var errOut bytes.Buffer
	if code := portalError(&errOut, errors.New("portal")); code != exitFailure || errOut.Len() == 0 {
		t.Fatalf("portal error code=%d out=%q", code, errOut.String())
	}
	if code := runCompletion([]string{"bad"}, &out, &errOut); code != exitUsage {
		t.Fatal("bad completion accepted")
	}
	if code := runCompletion([]string{"bash"}, &u4ErrorWriter{}, &errOut); code != exitFailure {
		t.Fatal("completion write failure ignored")
	}
	for _, shell := range []string{"bash", "zsh", "fish", "other"} {
		if completionScript(shell) == "" {
			t.Fatal(shell)
		}
	}
	_ = api.GetConfigResponse{}
}
