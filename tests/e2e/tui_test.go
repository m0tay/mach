//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/tests/e2e/harness"
)

func e6OpenView(t *testing.T, u *harness.TUI, view string) {
	t.Helper()
	u.Send(":")
	u.Type(view)
	u.Send("Enter")
	u.WaitFor("· "+view, 10*time.Second)
}

func e6WaitAction(t *testing.T, u *harness.TUI, action, name string) {
	t.Helper()
	u.WaitFor(action+" "+name, 30*time.Second)
	if strings.Contains(u.Screen(), "✗") {
		t.Fatalf("dashboard reported a failed %s action:\n%s", action, u.Screen())
	}
}

func e6LastLine(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return lines[i]
		}
	}
	return ""
}

func TestE6TUIDashboardVM(t *testing.T) {
	e := harness.Start(t)
	name := e.VM("debian")
	harness.Covers("vm ls", "vm start", "vm stop")

	u := e.TUI(120, 30)
	u.WaitFor(e6Cell(name), 10*time.Second)

	u.Send("/")
	u.Type(name)
	u.WaitFor("filter: "+name+" (enter applies, esc cancels)", 5*time.Second)
	u.Send("Enter")
	u.WaitFor("filter: "+name+" (esc clears)", 5*time.Second)
	e6Escape(t, e, u, "(esc clears)")

	u.Send("x")
	e6WaitAction(t, u, "stop", name)
	u.WaitFor("stopped", 30*time.Second)
	u.Send("s")
	e6WaitAction(t, u, "start", name)
	u.WaitFor("running", 30*time.Second)

	u.Send(":")
	u.Type("vm stop " + name[:len(name)-1])
	u.Send("Tab")
	u.WaitFor(":vm stop "+name+" ", 10*time.Second)
	e6Escape(t, e, u, ":vm stop ")
	u.Send(":")
	u.Type("vm create debian --n")
	u.Send("Tab")
	u.WaitFor(":vm create debian --name ", 10*time.Second)
	e6Escape(t, e, u, ":vm create ")

	u.Send(":")
	u.Type("vm ls")
	u.WaitFor(":vm ls", 5*time.Second)
	if line := e6LastLine(u.Screen()); !strings.Contains(line, ":vm ls") {
		t.Fatalf("prompt was not rendered on the last visible line: %q\n%s", line, u.Screen())
	}
	e6Escape(t, e, u, ":vm ls")
	u.Send("?")
	u.WaitFor("Mach dashboard help", 5*time.Second)
	u.Send("q")
	u.WaitFor("· vm", 5*time.Second)

	u.Send(":")
	u.Type("q")
	u.Send("Enter")
}

func TestE6TUIDashboardJobs(t *testing.T) {
	e := harness.Start(t)
	u := e.TUI(120, 30)
	u.WaitFor("· vm", 10*time.Second)

	harness.Covers("vm ls", "system logs")
	u.Send(":")
	u.Type("vm ls")
	u.Send("Enter")
	u.WaitFor("machctl vm ls", 10*time.Second)
	u.WaitFor("machctl vm ls · exit 0", 20*time.Second)
	// A prompt job opens its output pane, whose footer hides the ✓ status,
	// and the q that leaves the pane clears it; the pane title is what the
	// user sees, so that is the success signal asserted here.
	if !strings.Contains(u.Screen(), "NAME") {
		t.Fatalf("vm ls output pane did not contain the table header:\n%s", u.Screen())
	}
	u.Send("q")
	u.WaitFor("· vm", 5*time.Second)
	u.Send("!")
	u.WaitFor("machctl vm ls · exit 0", 5*time.Second)
	u.Send("q")
	u.WaitFor("· vm", 5*time.Second)

	u.Send(":")
	u.Type("system logs --follow")
	u.Send("Enter")
	u.WaitFor("machctl system logs --follow", 10*time.Second)
	u.Send("C-c")
	u.Send("q")
	u.WaitFor("· vm", 10*time.Second)
	if strings.Contains(u.Screen(), "✗ machctl system logs --follow") {
		t.Fatalf("stopping followed logs failed:\n%s", u.Screen())
	}

	u.Send(":")
	u.Type("q")
	u.Send("Enter")
}

func TestE6TUIDashboardCreateRefresh(t *testing.T) {
	e := harness.Start(t)
	name := e.Name("create")
	harness.Covers("vm create", "vm rm")
	t.Cleanup(func() { _ = e.Machctl("vm", "rm", name, "--force") })

	u := e.TUI(120, 30)
	u.WaitFor("· vm", 10*time.Second)
	u.Send(":")
	u.Type("vm create debian --name " + name)
	u.Send("Enter")
	u.WaitFor("machctl vm create debian --name "+name, 10*time.Second)
	u.WaitFor("machctl vm create debian --name "+name+" · exit 0", 5*time.Minute)
	u.Send("q")
	if screen := u.Screen(); strings.Contains(screen, "DeadlineExceeded") {
		t.Fatalf("dashboard create hit a deadline:\n%s", screen)
	}
	u.WaitFor(e6Cell(name), 10*time.Second)

	u.Send(":")
	u.Type("q")
	u.Send("Enter")
}

func TestE6TUIControllerViews(t *testing.T) {
	e := harness.Start(t)
	u := e.TUI(120, 30)
	u.WaitFor("· vm", 10*time.Second)

	harness.Covers("network status", "dns status", "config list", "system status")
	for _, view := range []string{"network", "dns", "config", "system"} {
		e6OpenView(t, u, view)
	}

	u.Send(":")
	u.Type("q")
	u.Send("Enter")
}

func TestE6TUIDockerViews(t *testing.T) {
	e := harness.Start(t)
	harness.Require(t, harness.Docker)
	u := e.TUI(120, 30)
	u.WaitFor("· vm", 10*time.Second)

	harness.Covers("docker status")
	for _, view := range []string{"containers", "images"} {
		e6OpenView(t, u, view)
	}

	u.Send(":")
	u.Type("q")
	u.Send("Enter")
}

func TestE6TUIKubernetesViews(t *testing.T) {
	e := harness.Start(t)
	harness.Require(t, harness.K3s)
	u := e.TUI(120, 30)
	u.WaitFor("· vm", 10*time.Second)

	harness.Covers("k8s status")
	for _, view := range []string{"pods", "deployments", "services", "nodes"} {
		e6OpenView(t, u, view)
	}

	u.Send(":")
	u.Type("q")
	u.Send("Enter")
}

// e6Cell is how the dashboard's 16-column NAME cell renders a VM name.
func e6Cell(name string) string {
	if runes := []rune(name); len(runes) > 16 {
		return string(runes[:15]) + "…"
	}
	return name
}

// e6Escape sends Escape and waits until text leaves the screen. A key sent
// right after a bare ESC byte would be read as Alt+key.
func e6Escape(t *testing.T, e *harness.Env, u *harness.TUI, text string) {
	t.Helper()
	u.Send("Escape")
	e.Eventually(5*time.Second, func() error {
		if strings.Contains(u.Screen(), text) {
			return fmt.Errorf("%q still on screen after Escape", text)
		}
		return nil
	})
}
