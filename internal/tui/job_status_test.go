package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Regression: a job's ✓/✗ result was set while its output pane was open,
// which has no status line, and the q that closed the pane cleared it, so the
// user never saw how the job ended.
func TestJobResultShownAfterClosingItsPane(t *testing.T) {
	for _, tc := range []struct {
		script, want string
	}{
		{"echo done", "✓ machctl vm start debian"},
		{"echo boom; exit 3", "✗ machctl vm start debian · exit 3"},
	} {
		m, cmd := startTestJob(t, tc.script)
		m = runJobUntilDone(t, m, cmd)
		if m.mode != modeLogs {
			t.Fatalf("%q: output did not open the job pane", tc.script)
		}
		m.width, m.height = 100, 10
		m, cmd = update(m, key("q"))
		if m.mode == modeLogs {
			t.Fatalf("%q: q did not close the pane", tc.script)
		}
		if cmd == nil {
			t.Fatalf("%q: no timer scheduled to clear the result", tc.script)
		}
		lines := strings.Split(ansi.Strip(m.view()), "\n")
		if last := lines[len(lines)-1]; !strings.Contains(last, tc.want) {
			t.Fatalf("%q: bottom line after q = %q, want %q", tc.script, last, tc.want)
		}
	}
}

// Opening a VM log pane must not inherit the last job: closing it reports
// nothing about that job.
func TestLogPaneDoesNotReportPreviousJob(t *testing.T) {
	m, cmd := startTestJob(t, "echo done")
	m = runJobUntilDone(t, m, cmd)
	m, _ = update(m, key("q"))
	m, _ = update(m, actionMsg{verb: "logs", label: "logs", name: "debian", text: "boot log\n"})
	if m.mode != modeLogs || m.logJob != 0 {
		t.Fatalf("log pane mode=%v logJob=%d", m.mode, m.logJob)
	}
	m, _ = update(m, key("q"))
	if strings.Contains(ansi.Strip(m.status), "machctl vm start") {
		t.Fatalf("closing the VM log pane reported the earlier job: %q", m.status)
	}
}
