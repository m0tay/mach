//go:build e2e

package e2e

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/m0tay/mach/tests/e2e/harness"
)

func TestPortalBasics(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("mach portal")
	name := e.VM("debian")

	t.Run("bare-shell-exit", func(t *testing.T) {
		result := e.TTY().Stdin(strings.NewReader("exit 3\n")).Mach()
		if result.Code != 3 {
			t.Fatalf("bare mach exit code = %d, want 3; output=%q", result.Code, result.Stdout)
		}
	})

	t.Run("portal-flags", func(t *testing.T) {
		cases := []struct {
			name string
			args []string
			want string
		}{
			{name: "machine", args: []string{"-m", name, "printf", "%s", "machine"}, want: "machine"},
			{name: "user", args: []string{"-m", name, "-u", "root", "id", "-un"}, want: "root"},
			{name: "directory", args: []string{"-m", name, "-C", "/tmp", "pwd"}, want: "/tmp"},
			{name: "environment", args: []string{"-m", name, "-e", "E5_PORTAL=value", "printenv", "E5_PORTAL"}, want: "value"},
			{name: "double-dash", args: []string{"-m", name, "--", "printf", "%s", "-passed"}, want: "-passed"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				result := e.Mach(tc.args...)
				if result.Code != 0 || strings.TrimSpace(result.Stdout) != tc.want {
					t.Fatalf("mach %v = code %d stdout %q stderr %q, want %q", tc.args, result.Code, result.Stdout, result.Stderr, tc.want)
				}
			})
		}
	})

	t.Run("guest-command-names", func(t *testing.T) {
		for _, command := range []string{"start", "stop", "docker"} {
			result := e.Mach("-m", name, command, "e5-not-a-real-subcommand")
			output := result.Stdout + result.Stderr
			if result.Code == 3 || !strings.Contains(output, command) || strings.Contains(result.Stderr, "Usage: mach") {
				t.Errorf("%s was not passed to the guest: code=%d stdout=%q stderr=%q", command, result.Code, result.Stdout, result.Stderr)
			}
		}
	})

	t.Run("stdin-and-checksum", func(t *testing.T) {
		result := e.Stdin(strings.NewReader("data")).Mach("-m", name, "--", "sha256sum")
		want := fmt.Sprintf("%x", sha256.Sum256([]byte("data")))
		if result.Code != 0 || !strings.HasPrefix(result.Stdout, want+"  -") || result.Stderr != "" {
			t.Fatalf("stdin result = code %d stdout %q stderr %q, want sha256 %s", result.Code, result.Stdout, result.Stderr, want)
		}
	})

	t.Run("large-stdout", func(t *testing.T) {
		const size = 100 << 20
		result := e.Mach("-m", name, "--", "head", "-c", fmt.Sprint(size), "/dev/zero")
		if result.Code != 0 || len(result.Stdout) != size || result.Stderr != "" {
			t.Fatalf("large stdout = code %d bytes %d stderr %q, want code 0 and %d bytes", result.Code, len(result.Stdout), result.Stderr, size)
		}
		if got, want := fmt.Sprintf("%x", sha256.Sum256([]byte(result.Stdout))), fmt.Sprintf("%x", e5ZeroDigest(size)); got != want {
			t.Fatalf("large stdout checksum = %s, want %s", got, want)
		}
	})

	t.Run("stderr-separation", func(t *testing.T) {
		result := e.Mach("-m", name, "--", "sh", "-c", "printf out; printf err >&2; exit 7")
		if result.Code != 7 || result.Stdout != "out" || result.Stderr != "err" {
			t.Fatalf("stderr separation = code %d stdout %q stderr %q", result.Code, result.Stdout, result.Stderr)
		}
	})
}

func TestPortalTTYAndWindow(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("mach portal")
	name := e.VM("debian")

	nonTTY := e.Mach("-m", name, "--", "sh", "-c", "test ! -t 0")
	if nonTTY.Code != 0 {
		t.Fatalf("non-tty stdin check = code %d stdout %q stderr %q", nonTTY.Code, nonTTY.Stdout, nonTTY.Stderr)
	}

	tty := e5RunPTY(t, e, &pty.Winsize{Rows: 33, Cols: 99}, "-m", name, "--", "sh", "-c", "stty size")
	if tty.Code != 0 || !strings.Contains(strings.ReplaceAll(tty.Stdout, "\r", ""), "33 99") {
		t.Fatalf("tty size = code %d output %q, want 33 99", tty.Code, tty.Stdout)
	}
}

func TestPortalSignalsAndExitCodes(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("mach portal")
	name := e.VM("debian")

	t.Run("exit-code", func(t *testing.T) {
		result := e.Mach("-m", name, "--", "sh", "-c", "exit 42")
		if result.Code != 42 {
			t.Fatalf("exit code = %d, want 42; stderr=%q", result.Code, result.Stderr)
		}
	})
	t.Run("guest-signal-mapping", func(t *testing.T) {
		result := e.Mach("-m", name, "--", "sh", "-c", "kill -TERM $$")
		if result.Code != 143 {
			t.Fatalf("signal exit code = %d, want 143; stderr=%q", result.Code, result.Stderr)
		}
	})
	t.Run("ctrl-c-forwarding", func(t *testing.T) {
		result := e5SignalPTY(t, e, name, syscall.SIGINT)
		if result.Code != 130 {
			t.Fatalf("Ctrl-C exit code = %d, want 130; output=%q", result.Code, result.Stdout)
		}
	})
	t.Run("sigterm-forwarding", func(t *testing.T) {
		result := e5SignalPTY(t, e, name, syscall.SIGTERM)
		if result.Code != 143 {
			t.Fatalf("SIGTERM exit code = %d, want 143; output=%q", result.Code, result.Stdout)
		}
	})
}

func TestPortalAutoStartsStoppedVM(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("mach portal", "vm stop", "vm inspect")
	name := e.VM("debian")
	e.MustMachctl("vm", "stop", name)
	e.Eventually(30*time.Second, func() error {
		result := e.Machctl("vm", "inspect", name)
		if result.Code != 0 || !strings.Contains(strings.ToLower(result.Stdout), "stopped") {
			return fmt.Errorf("vm inspect: code %d stdout %q stderr %q", result.Code, result.Stdout, result.Stderr)
		}
		return nil
	})
	result := e.Mach("-m", name, "--", "true")
	if result.Code != 0 {
		t.Fatalf("mach did not auto-start stopped VM: code %d stdout %q stderr %q", result.Code, result.Stdout, result.Stderr)
	}
}

func TestPortalMissingVM(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("mach portal")
	missing := e.Name("missing")
	result := e.Mach("-m", missing, "--", "true")
	if result.Code != 3 || !strings.Contains(strings.ToLower(result.Stderr), "not found") {
		t.Fatalf("missing VM = code %d stdout %q stderr %q, want exit 3 and not-found error", result.Code, result.Stdout, result.Stderr)
	}
}

func TestPortalUsersShare(t *testing.T) {
	harness.Require(t, harness.Share)
	e := harness.Start(t)
	harness.Covers("mach portal")
	name := e.VM("debian", harness.SharedUsers())
	result := e.Mach("-m", name, "--", "sh", "-c", "test -d /Users && ls -ld /Users")
	if result.Code != 0 || !strings.Contains(result.Stdout, "/Users") {
		t.Fatalf("shared /Users = code %d stdout %q stderr %q", result.Code, result.Stdout, result.Stderr)
	}
}

func TestPortalIsolatedUsersAbsent(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("mach portal")
	name := e.VM("debian")
	result := e.Mach("-m", name, "--", "sh", "-c", "test ! -d /Users")
	if result.Code != 0 {
		t.Fatalf("isolated /Users check = code %d stdout %q stderr %q", result.Code, result.Stdout, result.Stderr)
	}
}

func e5ZeroDigest(size int) [sha256.Size]byte {
	h := sha256.New()
	zeroes := make([]byte, 1<<20)
	for size > 0 {
		chunk := len(zeroes)
		if size < chunk {
			chunk = size
		}
		_, _ = h.Write(zeroes[:chunk])
		size -= chunk
	}
	var digest [sha256.Size]byte
	copy(digest[:], h.Sum(nil))
	return digest
}

func e5RunPTY(t *testing.T, e *harness.Env, size *pty.Winsize, args ...string) harness.Result {
	t.Helper()
	started := time.Now()
	command := exec.Command(filepath.Join(e.Bin(), "mach"), args...)
	command.Env = e5Env(e)
	ptmx, err := pty.StartWithSize(command, size)
	if err != nil {
		return harness.Result{Code: 1, Stderr: err.Error(), Duration: time.Since(started)}
	}
	output, readErr := io.ReadAll(ptmx)
	_ = ptmx.Close()
	waitErr := command.Wait()
	if readErr != nil && waitErr == nil {
		waitErr = readErr
	}
	return e5Result(string(output), "", waitErr, started)
}

func e5SignalPTY(t *testing.T, e *harness.Env, name string, signal syscall.Signal) harness.Result {
	t.Helper()
	started := time.Now()
	command := exec.Command(filepath.Join(e.Bin(), "mach"), "-m", name, "--", "sh", "-c", `printf e5-ready; exec sleep 1000`)
	command.Env = e5Env(e)
	ptmx, err := pty.Start(command)
	if err != nil {
		return harness.Result{Code: 1, Stderr: err.Error(), Duration: time.Since(started)}
	}
	readDone := make(chan struct{})
	ready := make(chan struct{}, 1)
	var output []byte
	go func() {
		buffer := make([]byte, 8192)
		for {
			n, readErr := ptmx.Read(buffer)
			if n > 0 {
				output = append(output, buffer[:n]...)
				if strings.Contains(string(output), "e5-ready") {
					select {
					case ready <- struct{}{}:
					default:
					}
				}
			}
			if readErr != nil {
				break
			}
		}
		close(readDone)
	}()
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		_ = command.Process.Kill()
		_ = command.Wait()
		_ = ptmx.Close()
		t.Fatalf("guest signal command did not start")
	}
	if err := command.Process.Signal(signal); err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		_ = ptmx.Close()
		t.Fatalf("signal mach: %v", err)
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- command.Wait() }()
	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-time.After(30 * time.Second):
		_ = command.Process.Kill()
		waitErr = <-waitDone
		t.Fatalf("mach did not forward signal")
	}
	_ = ptmx.Close()
	<-readDone
	return e5Result(string(output), "", waitErr, started)
}

func e5Result(stdout, stderr string, err error, started time.Time) harness.Result {
	code := 0
	if err != nil {
		code = 1
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
	}
	return harness.Result{Stdout: stdout, Stderr: stderr, Code: code, Duration: time.Since(started)}
}

func e5Env(e *harness.Env) []string {
	values := append([]string(nil), os.Environ()...)
	return e5SetEnv(e5SetEnv(e5SetEnv(e5SetEnv(e5SetEnv(e5SetEnv(values, "MACH_HOME", e.Root()), "HOME", e.Home()), "DOCKER_CONFIG", filepath.Join(e.Home(), ".docker")), "KUBECONFIG", filepath.Join(e.Home(), ".kube", "config")), "GOCOVERDIR", filepath.Join(e.Root(), "cover")), "PATH", e.Bin()+":/usr/bin:/bin:/usr/sbin:/sbin")
}

func e5SetEnv(values []string, key, value string) []string {
	prefix := key + "="
	filtered := values[:0]
	for _, valueWithKey := range values {
		if !strings.HasPrefix(valueWithKey, prefix) {
			filtered = append(filtered, valueWithKey)
		}
	}
	return append(filtered, prefix+value)
}
