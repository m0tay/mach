//go:build e2e

package e2e

// The upgrade journey is intentionally covered by just test-go-upgrade-live,
// which already exercises the staged archive path and state preservation.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/m0tay/mach/tests/e2e/harness"
)

func TestE7FirstRun(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("mach portal", "vm default", "vm ls", "vm stop", "vm rm")

	t.Cleanup(func() {
		defaultVM := e.Machctl("vm", "default")
		if defaultVM.Code != 0 {
			return
		}
		name := e7DefaultName(defaultVM.Stdout)
		if name == "" {
			return
		}
		_ = e.Machctl("vm", "stop", name)
		_ = e.Machctl("vm", "rm", name, "--force")
	})

	// Bare mach asks before creating the default VM (cmd/mach/portal.go),
	// then opens a shell: answer y, wait for the shell, then exit 7.
	first := e7FirstRunConversation(t, e)
	if first.Code != 7 {
		t.Fatalf("bare mach exit code = %d, want 7; output=%q", first.Code, first.Stdout)
	}
	defaultVM := e.Machctl("vm", "default")
	if defaultVM.Code != 0 {
		t.Fatalf("vm default after first run: %+v", defaultVM)
	}
	name := e7DefaultName(defaultVM.Stdout)
	if name == "" {
		t.Fatalf("vm default did not return a machine name: %q", defaultVM.Stdout)
	}
	firstList := e.Machctl("vm", "ls", "--json")
	if firstList.Code != 0 || !strings.Contains(firstList.Stdout, name) {
		t.Fatalf("vm ls after first run: %+v", firstList)
	}

	second := e.Mach("-m", name, "true")
	if second.Code != 0 {
		t.Fatalf("second mach command: %+v", second)
	}
	if second.Duration >= first.Duration {
		t.Fatalf("second mach run took %s, not less than first run %s", second.Duration, first.Duration)
	}
	secondList := e.Machctl("vm", "ls", "--json")
	var listed struct {
		Machines []struct {
			Name string `json:"name"`
		} `json:"machines"`
	}
	if secondList.Code != 0 || json.Unmarshal([]byte(secondList.Stdout), &listed) != nil || len(listed.Machines) != 1 || listed.Machines[0].Name != name {
		t.Fatalf("second vm ls did not show exactly one reused VM %q: %+v", name, secondList)
	}
}

func TestE7RestartSurvival(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm create", "vm start", "vm stop", "vm rm", "vm ls", "vm inspect", "system logs")
	name := e.VM("debian")
	identity := e7MachineIdentity(t, e.Machctl("vm", "inspect", name, "--json"))

	e.RestartController()
	listed := e7MachineIdentity(t, e.Machctl("vm", "inspect", name, "--json"))
	if listed != identity {
		t.Fatalf("machine identity changed across controller restart: before=%q after=%q", identity, listed)
	}
	if result := e.Machctl("vm", "ls"); result.Code != 0 || !strings.Contains(result.Stdout, name) {
		t.Fatalf("vm ls after controller restart: %+v", result)
	}
	if result := e.Machctl("vm", "start", name); result.Code != 0 {
		t.Fatalf("vm start after controller restart: %+v", result)
	}
	e.Eventually(10*time.Minute, func() error {
		result := e.Mach("-m", name, "true")
		if result.Code != 0 {
			return fmt.Errorf("guest after controller restart: %d %s", result.Code, strings.TrimSpace(result.Stderr))
		}
		return nil
	})

	logs := e.Machctl("system", "logs", "--file", "controller", "--json")
	if logs.Code != 0 || strings.Count(logs.Stdout, `"kind":"controller.started"`) < 2 {
		t.Fatalf("controller log did not show two starts: %+v", logs)
	}

	t.Run("docker", func(t *testing.T) {
		harness.Require(t, harness.Docker)
		harness.Covers("docker enable", "docker start", "docker status")
		if result := e.Machctl("docker", "enable"); result.Code != 0 {
			t.Fatalf("enable docker before restart: %+v", result)
		}
		e.RestartController()
		if result := e.Machctl("docker", "start"); result.Code != 0 || !strings.Contains(result.Stdout, "docker: running") {
			t.Fatalf("docker start after controller restart: %+v", result)
		}
		status := e.Machctl("docker", "status")
		if status.Code != 0 || !e3Field(status.Stdout, "state", "running") {
			t.Fatalf("docker status after controller restart: %+v", status)
		}
	})
}

func TestE7DNSPublishedPort(t *testing.T) {
	e := harness.Start(t)
	harness.Require(t, harness.Docker)
	harness.Require(t, harness.Network)
	harness.Covers("config set", "docker enable")
	docker := harness.LookHost(t, "docker")
	dig := harness.LookHost(t, "dig")
	curl := harness.LookHost(t, "curl")
	name := e.Name("dns-web")
	t.Cleanup(func() {
		_ = e.Host(docker, "--context", "mach", "rm", "--force", name)
		_ = e.Machctl("docker", "disable")
	})
	if result := e.Machctl("docker", "enable"); result.Code != 0 {
		t.Fatalf("docker enable: %+v", result)
	}

	// Published on every guest interface: Mach forwards it to 127.0.0.1 on
	// the Mac, and the engine VM's own address serves it too.
	run := e.Host(docker, "--context", "mach", "run", "-d", "--name", name, "-p", "0:80", "nginx:alpine")
	if run.Code != 0 || strings.TrimSpace(run.Stdout) == "" {
		t.Fatalf("docker run: %+v", run)
	}
	portResult := e.Host(docker, "--context", "mach", "port", name, "80/tcp")
	if portResult.Code != 0 {
		t.Fatalf("docker port: %+v", portResult)
	}
	port := e7PublishedPort(t, portResult.Stdout)
	e.Eventually(2*time.Minute, func() error {
		if r := e.Host(curl, "--silent", "--show-error", "--fail", "--max-time", "2", fmt.Sprintf("http://127.0.0.1:%d/", port)); r.Code != 0 {
			return fmt.Errorf("published port 127.0.0.1:%d: %s", port, strings.TrimSpace(r.Stderr))
		}
		return nil
	})

	// lookupDNS (internal/control/dns.go) answers running VM names only.
	// config set dns.enabled starts the private listener; never dns enable.
	if result := e.Machctl("config", "set", "dns.enabled", "true"); result.Code != 0 {
		t.Fatalf("enable private DNS listener: %+v", result)
	}
	_, dnsPort, err := net.SplitHostPort(e.DNSAddress())
	if err != nil {
		t.Fatalf("parse private DNS address %q: %v", e.DNSAddress(), err)
	}
	const host = "mach-system.mach.local"
	var address string
	e.Eventually(2*time.Minute, func() error {
		result := e.Host(dig, "@127.0.0.1", "-p", dnsPort, "+short", host)
		fields := strings.Fields(result.Stdout)
		if result.Code != 0 || len(fields) == 0 || net.ParseIP(fields[0]) == nil {
			return fmt.Errorf("dig %s: exit %d %q %s", host, result.Code, result.Stdout, strings.TrimSpace(result.Stderr))
		}
		address = fields[0]
		return nil
	})
	request := e.Host(curl, "--silent", "--show-error", "--fail", "--max-time", "5", "--resolve", fmt.Sprintf("%s:%d:%s", host, port, address), fmt.Sprintf("http://%s:%d/", host, port))
	if request.Code != 0 || !strings.Contains(strings.ToLower(request.Stdout), "nginx") {
		t.Fatalf("published port through %s at %s:%d: %+v", host, address, port, request)
	}
	if missing := e.Host(dig, "@127.0.0.1", "-p", dnsPort, "+short", name+".mach.local"); strings.TrimSpace(missing.Stdout) != "" {
		t.Fatalf("container names are not DNS names, but %s.mach.local answered %q", name, missing.Stdout)
	}
}

func TestE7RequestIDTracing(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm stop", "system logs")
	// Successful RPCs are logged at debug level only (logx.rpcLog); a failed
	// dashboard job is what a user traces, and it is logged by default.
	missing := e.Name("missing")
	u := e.TUI(120, 30)
	u.WaitFor("· vm", 10*time.Second)
	u.Send(":")
	u.Type("vm stop " + missing)
	u.Send("Enter")
	u.WaitFor("machctl vm stop "+missing+" · exit 3", 20*time.Second)

	var requestID string
	e.Eventually(30*time.Second, func() error {
		requestID = e7JobRequestID(t, filepath.Join(e.Root(), "logs", "client.log"), "vm", "stop", missing)
		if requestID == "" {
			return fmt.Errorf("dashboard job request ID is not in client.log")
		}
		return nil
	})
	e.Eventually(30*time.Second, func() error {
		data, err := os.ReadFile(filepath.Join(e.Root(), "logs", "machd.log"))
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, `"request_id":"`+requestID+`"`) && strings.Contains(line, `"msg":"rpc failed"`) {
				return nil
			}
		}
		return fmt.Errorf("request ID %s has no rpc failed line in machd.log", requestID)
	})
	if result := e.Machctl("system", "logs", "--file", "controller", "--request", requestID, "--json"); result.Code != 0 || !strings.Contains(result.Stdout, requestID) {
		t.Fatalf("filtered controller log for request %s: %+v", requestID, result)
	}
}

func TestGuestUnits(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm create", "vm start", "vm stop", "vm upload", "vm download", "vm rm", "mach portal")
	vm := e.VM("debian")
	packages := []struct {
		name string
		path string
	}{
		{name: "guest", path: "./internal/guest/"},
		{name: "mach-agent", path: "./cmd/mach-agent/"},
	}
	outputDir := t.TempDir()
	for _, pkg := range packages {
		pkg := pkg
		t.Run(pkg.name, func(t *testing.T) {
			binary := filepath.Join(outputDir, pkg.name+".test")
			e7BuildGuestTest(t, e, binary, pkg.path)
			guestBinary := "/tmp/" + e.Name(pkg.name+"-test")
			coverageDir := "/tmp/" + e.Name(pkg.name+"-cov")
			archive := "/tmp/" + e.Name(pkg.name+"-cov.tar.gz")
			payload, err := os.ReadFile(binary)
			if err != nil {
				t.Fatal(err)
			}
			if result := e.Stdin(bytes.NewReader(payload)).Machctl("vm", "upload", vm, guestBinary); result.Code != 0 {
				t.Fatalf("upload %s: %+v", pkg.name, result)
			}
			if result := e.Mach("-m", vm, "chmod", "+x", guestBinary); result.Code != 0 {
				t.Fatalf("chmod %s: %+v", pkg.name, result)
			}
			if result := e.Mach("-m", vm, "mkdir", "-p", coverageDir); result.Code != 0 {
				t.Fatalf("create guest coverage dir: %+v", result)
			}
			run := e.Mach("-m", vm, guestBinary, "-test.v", "-test.gocoverdir="+coverageDir)
			if run.Code != 0 {
				t.Fatalf("guest tests %s: %+v", pkg.name, run)
			}
			if result := e.Mach("-m", vm, "tar", "-czf", archive, "-C", coverageDir, "."); result.Code != 0 {
				t.Fatalf("tar coverage %s: %+v", pkg.name, result)
			}
			download := e.Machctl("vm", "download", vm, archive)
			if download.Code != 0 || len(download.Stdout) == 0 {
				t.Fatalf("download coverage %s: %+v", pkg.name, download)
			}
			destination := e7GuestCoverageDir(t, e)
			if err := e7ExtractCoverage(destination, []byte(download.Stdout)); err != nil {
				t.Fatalf("extract coverage %s: %v", pkg.name, err)
			}
		})
	}
}

func e7DefaultName(output string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(output), "default: "))
}

func e7MachineIdentity(t *testing.T, result harness.Result) string {
	t.Helper()
	if result.Code != 0 {
		t.Fatalf("machine inspect failed: %+v", result)
	}
	var response struct {
		Machine struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"machine"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &response); err != nil {
		t.Fatalf("decode machine identity: %v\n%s", err, result.Stdout)
	}
	if response.Machine.ID == "" || response.Machine.Name == "" {
		t.Fatalf("machine identity is incomplete: %q", result.Stdout)
	}
	return response.Machine.ID + ":" + response.Machine.Name
}

func e7PublishedPort(t *testing.T, output string) int {
	t.Helper()
	for _, field := range strings.Fields(output) {
		if _, port, err := net.SplitHostPort(field); err == nil {
			var value int
			if _, err := fmt.Sscanf(port, "%d", &value); err == nil && value > 0 && value <= 65535 {
				return value
			}
		}
	}
	t.Fatalf("no published port in %q", output)
	return 0
}

func e7JobRequestID(t *testing.T, path string, args ...string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		var record struct {
			Message string   `json:"msg"`
			Request string   `json:"request_id"`
			Args    []string `json:"args"`
		}
		if json.Unmarshal([]byte(line), &record) == nil && record.Message == "job start" && record.Request != "" && slices.Equal(record.Args, args) {
			return record.Request
		}
	}
	return ""
}

func e7BuildGuestTest(t *testing.T, e *harness.Env, output, pkg string) {
	t.Helper()
	goPath := harness.LookHost(t, "go")
	command := exec.Command(goPath, "test", "-c", "-cover", "-o", output, pkg)
	command.Dir = e7RepoRoot(t)
	command.Env = e7GuestBuildEnv(e)
	var stderr bytes.Buffer
	command.Stdout = io.Discard
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("build guest test %s: %v\n%s", pkg, err, stderr.String())
	}
	if _, err := os.Stat(output); err != nil {
		if os.IsNotExist(err) {
			t.Skipf("%s has no Go tests", pkg)
		}
		t.Fatalf("guest test binary %s: %v", pkg, err)
	}
}

func e7GuestBuildEnv(e *harness.Env) []string {
	values := append([]string(nil), os.Environ()...)
	values = e7SetEnv(values, "GOOS", "linux")
	values = e7SetEnv(values, "GOARCH", "arm64")
	values = e7SetEnv(values, "CGO_ENABLED", "0")
	values = e7SetEnv(values, "GOFLAGS", "-mod=mod")
	values = e7SetEnv(values, "GOPROXY", "off")
	values = e7SetEnv(values, "HOME", e.Home())
	return values
}

func e7SetEnv(values []string, key, value string) []string {
	prefix := key + "="
	filtered := values[:0]
	for _, entry := range values {
		if !strings.HasPrefix(entry, prefix) {
			filtered = append(filtered, entry)
		}
	}
	return append(filtered, prefix+value)
}

func e7RepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd() // go test runs in tests/e2e
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(wd, "..", "..")
}

func e7GuestCoverageDir(t *testing.T, e *harness.Env) string {
	t.Helper()
	if root := os.Getenv("GOCOVERDIR"); root != "" {
		run := strings.TrimPrefix(filepath.Base(e.Root()), "me-")
		path := filepath.Join(root, "guest-"+run)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	return t.TempDir()
}

func e7ExtractCoverage(destination string, data []byte) error {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer reader.Close()
	archive := tar.NewReader(reader)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(header.Name)
		if filepath.IsAbs(header.Name) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe coverage archive path %q", header.Name)
		}
		path := filepath.Join(destination, clean)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(file, archive)
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
}

// e7FirstRunConversation drives bare mach on a pty: it waits for the create
// prompt, answers y, waits for the guest shell, and exits 7. A deadline stops
// a hung conversation instead of blocking the suite.
func e7FirstRunConversation(t *testing.T, e *harness.Env) harness.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	started := time.Now()
	command := e.Command(ctx, "mach")
	ptmx, err := pty.StartWithSize(command, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	defer ptmx.Close()
	var mu sync.Mutex
	var output bytes.Buffer
	go func() {
		buffer := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buffer)
			mu.Lock()
			output.Write(buffer[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	waitFor := func(what string, match func(string) bool) {
		t.Helper()
		e.Eventually(9*time.Minute, func() error {
			mu.Lock()
			defer mu.Unlock()
			if match(output.String()) {
				return nil
			}
			return fmt.Errorf("waiting for %s; output so far: %q", what, output.String())
		})
	}
	waitFor("create prompt", func(out string) bool { return strings.Contains(out, "[y/N]") })
	_, _ = ptmx.Write([]byte("y\n"))
	// The shell prompt ends with "$ " or "# " after the VM boots.
	waitFor("guest shell", func(out string) bool {
		after := out[strings.Index(out, "[y/N]"):]
		return strings.Contains(after, "$ ") || strings.Contains(after, "# ")
	})
	_, _ = ptmx.Write([]byte("exit 7\n"))
	waitErr := command.Wait()
	mu.Lock()
	defer mu.Unlock()
	code := 0
	if waitErr != nil {
		code = 1
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) {
			code = exit.ExitCode()
		}
	}
	return harness.Result{Stdout: output.String(), Code: code, Duration: time.Since(started)}
}
