//go:build e2e

package harness

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func u1TestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MACH_HOME", filepath.Join(t.TempDir(), "mach"))
	t.Setenv("DOCKER_CONFIG", filepath.Join(t.TempDir(), ".docker"))
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), ".kube", "config"))
}

func TestU1NameUniqueness(t *testing.T) {
	u1TestEnv(t)
	e := &Env{t: t, run: "abc123"}
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		name := e.Name("case")
		if seen[name] || !strings.HasPrefix(name, "e2e-abc123-") {
			t.Fatalf("bad duplicate or prefix: %q", name)
		}
		seen[name] = true
	}
}

func TestU1ResultCapture(t *testing.T) {
	u1TestEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "machctl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf out\nprintf err >&2\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := &Env{t: t, root: dir, bin: dir, dns: "127.0.0.1:1", proxy: "127.0.0.1:2"}
	result := e1Run(e, "machctl")
	if result.Code != 7 || result.Stdout != "out" || result.Stderr != "err" || result.Duration <= 0 {
		t.Fatalf("result=%+v", result)
	}
}

func TestU1Artifacts(t *testing.T) {
	u1TestEnv(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		filepath.Join(root, "logs", "controller.log"): "controller",
		filepath.Join(root, "run", "worker.log"):      "worker",
		filepath.Join(root, "controller.log"):         "stderr",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := &Env{t: t, root: root, run: "art123", bin: t.TempDir()}
	dest := e1Artifacts(e)
	for path, want := range map[string]string{
		filepath.Join(dest, "logs", "controller.log"): "controller",
		filepath.Join(dest, "run", "worker.log"):      "worker",
		filepath.Join(dest, "controller.log"):         "stderr",
	} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("artifact %s=%q,%v", path, got, err)
		}
	}
	_ = os.RemoveAll(dest)
}

func TestU1PreflightRefusals(t *testing.T) {
	u1TestEnv(t)
	oldStatfs, oldMemory, oldLock := e1Statfs, e1Memory, e1TakeLock
	t.Cleanup(func() { e1Statfs, e1Memory, e1TakeLock = oldStatfs, oldMemory, oldLock })
	e1Statfs = func(string) (uint64, error) { return e1MinDisk - 1, nil }
	e1Memory = func() uint64 { return e1MinMemory }
	if _, err := e1Preflight(filepath.Join("/private/tmp", "me-low")); err == nil || !strings.Contains(err.Error(), "disk") {
		t.Fatalf("low disk err=%v", err)
	}

	realHome, err := e1RealHome()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e1Preflight(filepath.Join(realHome, ".mach")); err == nil {
		t.Fatal("accepted real ~/.mach")
	}
	link := filepath.Join("/private/tmp", "me-link-test")
	_ = os.Remove(link)
	if err := os.Symlink(filepath.Join(realHome, ".mach"), link); err == nil {
		defer os.Remove(link)
		if _, err := e1Preflight(link); err == nil {
			t.Fatal("accepted symlink to real ~/.mach")
		}
	}

	e1Statfs = func(string) (uint64, error) { return e1MinDisk, nil }
	lock, err := e1Lock("/private/tmp/me.lock")
	if err != nil {
		t.Skipf("sandbox blocked lock self-test: %v", err)
	}
	defer e1Close(lock)
	if _, err := e1Preflight(filepath.Join("/private/tmp", "me-held")); err == nil || !strings.Contains(err.Error(), "me.lock") {
		t.Fatalf("held lock err=%v", err)
	}

}

func TestU1Eventually(t *testing.T) {
	u1TestEnv(t)
	e := &Env{t: t}
	tries := 0
	e.Eventually(time.Second, func() error {
		tries++
		if tries == 3 {
			return nil
		}
		return errors.New("not yet")
	})
	if tries != 3 {
		t.Fatalf("tries=%d", tries)
	}
}

func TestU1TUI(t *testing.T) {
	u1TestEnv(t)
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("sandbox has no tmux")
	}
	probe := "mach-e2e-probe-" + filepath.Base(t.TempDir())
	if output, err := exec.Command("tmux", "-L", probe, "new-session", "-d", "-s", "probe").CombinedOutput(); err != nil {
		t.Skipf("sandbox blocked tmux: %v: %s", err, output)
	} else {
		_, _ = exec.Command("tmux", "-L", probe, "kill-server").CombinedOutput()
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	program := "#!/bin/sh\nprintf 'ready\\n'\nwhile IFS= read -r line; do printf 'got:%s\\n' \"$line\"; done\n"
	if err := os.WriteFile(filepath.Join(bin, "machctl"), []byte(program), 0o700); err != nil {
		t.Fatal(err)
	}
	e := &Env{t: t, root: root, run: "tui123", bin: bin, dns: "127.0.0.1:1", proxy: "127.0.0.1:2"}
	u := e.TUI(80, 24)
	u.WaitFor("ready", time.Second)
	u.Type("hello")
	u.Send("Enter")
	u.WaitFor("got:hello", time.Second)
}

func TestU1HostRefusesRealHostTools(t *testing.T) {
	for _, name := range []string{"sudo", "launchctl", "container", "pkill"} {
		if !slices.Contains(hostRefused, name) {
			t.Fatalf("%s is not refused", name)
		}
	}
	Covers("vm ls", "vm ls")
	if Covered()["vm ls"] < 2 {
		t.Fatalf("covered=%v", Covered())
	}
}
