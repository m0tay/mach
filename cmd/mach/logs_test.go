package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestReadFileLogsFiltersAndFormats(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(logx.Dir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-20 * time.Minute).Format(time.RFC3339Nano)
	now := time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
	if err := os.WriteFile(filepath.Join(logx.Dir(root), "machd.log.1"), []byte("malformed\n{"+`"time":"`+old+`","level":"INFO","component":"old","msg":"old"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logx.Dir(root), "machd.log"), []byte("{"+`"time":"`+now+`","level":"ERROR","component":"control","request_id":"r1","msg":"failed","code":"Unavailable"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := adminCommand{file: "controller", lines: 20, level: "error", request: "r1"}
	text, err := readLogFiles(root, args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "failed") || strings.Contains(text, "old") || !strings.Contains(text, "malformed") {
		t.Fatalf("filtered=%q", text)
	}
	args = adminCommand{file: "controller", lines: 20}
	text, err = readLogFiles(root, args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "malformed") || !strings.Contains(text, "ERROR control [r1] failed") {
		t.Fatalf("human=%q", text)
	}
}

func TestSystemBundleContents(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(root, "logs", "machd.log"), filepath.Join(root, "run", "one.log"), filepath.Join(root, "config.yaml")} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := bundleRunner
	defer func() { bundleRunner = old }()
	bundleRunner = func(context.Context, string, string) ([]byte, error) { return []byte("fake\n"), nil }
	destination := filepath.Join(root, "bundle.tar.gz")
	if code := runSystemBundle(context.Background(), root, destination, io.Discard, io.Discard); code != 0 {
		t.Fatal(code)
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
	seen := map[string]bool{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		seen[header.Name] = true
	}
	for _, name := range []string{"logs/machd.log", "run/one.log", "config.yaml", "version.txt", "uname.txt"} {
		if !seen[name] {
			t.Errorf("missing %s", name)
		}
	}
	for _, name := range []string{"ssh/id_ed25519", "disk.raw", "kubeconfig", "cert.pem"} {
		if seen[name] {
			t.Errorf("excluded %s", name)
		}
	}
}

func TestFileLogsFollowRotation(t *testing.T) {
	root := t.TempDir()
	dir := logx.Dir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "machd.log")
	if err := os.WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output strings.Builder
	done := make(chan int, 1)
	go func() {
		done <- runFileLogs(ctx, root, adminCommand{file: "controller", follow: true, lines: 20}, &output, io.Discard)
	}()
	time.Sleep(130 * time.Millisecond)
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(130 * time.Millisecond)
	cancel()
	<-done
	if !strings.Contains(output.String(), "one") || !strings.Contains(output.String(), "two") {
		t.Fatalf("follow output=%q", output.String())
	}
}

func TestMachRequestIDAndTimeoutHint(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MACH_HOME", root)
	t.Setenv("MACH_REQUEST_ID", "job42")
	t.Setenv("MACH_LOG_LEVEL", "info")
	if code := run(context.Background(), "machctl", []string{"version"}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatal(code)
	}
	data, err := os.ReadFile(filepath.Join(logx.Dir(root), logx.ClientFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"request_id":"job42"`) {
		t.Fatalf("request id missing: %s", data)
	}
	invocationRequestID = "job42"
	defer func() { invocationRequestID = "" }()
	message := adminErrorMessage("vm ls", root, status.Error(codes.DeadlineExceeded, "timeout"))
	if !strings.Contains(message, "see: machctl system logs --file controller --request job42") {
		t.Fatalf("hint missing: %s", message)
	}
}

func TestSystemLogCompletionFlags(t *testing.T) {
	got := completeMachctl(context.Background(), nil, []string{"system", "logs", "--"})
	want := []string{"--file", "--lines", "--follow", "--level", "--request", "--since", "--json"}
	for _, value := range want {
		found := false
		for _, candidate := range got {
			if candidate.Value == value {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("completion missing %s", value)
		}
	}
}
