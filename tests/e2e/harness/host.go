//go:build e2e

package harness

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

var (
	coveredMu sync.Mutex
	covered   = map[string]int{}
)

// Covers records that the calling case exercises each "group verb" command,
// for example harness.Covers("vm create", "vm rm"). The command-coverage
// meta-test reads these calls from the test sources, so pass string literals.
func Covers(commands ...string) {
	coveredMu.Lock()
	defer coveredMu.Unlock()
	for _, command := range commands {
		covered[command]++
	}
}

// Covered returns the commands recorded by Covers in this test process.
func Covered() map[string]int {
	coveredMu.Lock()
	defer coveredMu.Unlock()
	out := make(map[string]int, len(covered))
	for k, v := range covered {
		out[k] = v
	}
	return out
}

// hostRefused names host programs a case must never drive: they act on the
// user's real machine (privileges, launchd, packages, processes, or the
// system-wide Apple container service).
var hostRefused = []string{"sudo", "launchctl", "brew", "killall", "pkill", "kill", "osascript", "container", "darwin-rebuild", "nix-darwin", "dscl", "networksetup", "scutil"}

// LookHost finds a host program on the test runner's PATH and returns its
// absolute path, skipping the test when it is not installed.
func LookHost(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return absolute
}

// Host runs a host program (docker, kubectl, bash, …) by absolute path with
// the same isolated environment as machctl: private HOME, DOCKER_CONFIG and
// KUBECONFIG. Get the path from LookHost. Refused programs fail the test.
func (e *Env) Host(path string, args ...string) Result {
	e.t.Helper()
	if !filepath.IsAbs(path) {
		e.t.Fatalf("harness.Host needs an absolute path, got %q", path)
	}
	if slices.Contains(hostRefused, filepath.Base(path)) {
		e.t.Fatalf("harness.Host refuses %s: it acts on the real host", filepath.Base(path))
	}
	return e1RunPath(e, path, args...)
}

// Root is the private MACH_HOME of this run.
func (e *Env) Root() string { return e.root }

// Home is the private HOME given to every child process.
func (e *Env) Home() string { return filepath.Join(e.root, "home") }

// Bin is the directory holding the cover-built machd, machctl, mach and mach-agent.
func (e *Env) Bin() string { return e.bin }

// Command returns an unstarted machctl, mach or machd command (by name, from
// Bin) carrying the run's isolated environment, for cases that need their own
// context, pty or signals. Prefer Machctl/Mach when those are enough.
func (e *Env) Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	e.t.Helper()
	if name != "machctl" && name != "mach" && name != "machd" {
		e.t.Fatalf("harness.Command runs only machctl, mach or machd, not %q", name)
	}
	command := exec.CommandContext(ctx, filepath.Join(e.bin, name), args...)
	command.Env = e1Env(e)
	return command
}

// RestartController stops the private foreground controller by its own PID
// (SIGTERM, then SIGKILL after 10 s) and starts it again on the same root.
// Never touches launchd. VM workers are tied to the controller by a parent
// watchdog, so running VMs stop with it.
func (e *Env) RestartController() {
	e.t.Helper()
	e1StopController(e)
	if err := e1StartController(e); err != nil {
		e.t.Fatalf("restart e2e controller: %v", err)
	}
}

// DNSAddress is the private controller's DNS listener (127.0.0.1:port), for
// `dig @127.0.0.1 -p PORT`. The host /etc/resolver is never involved.
func (e *Env) DNSAddress() string { return e.dns }
