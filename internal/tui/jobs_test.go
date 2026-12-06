package tui

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func testJobModel(script string) Model {
	m := NewModel(context.Background(), nil, "test")
	m.shell = Shell{Groups: []string{"vm", "config"}, Command: func([]string) *exec.Cmd {
		return exec.Command("/bin/sh", "-c", script)
	}}
	return m
}

func runJobUntilDone(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("start returned nil command")
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("job did not finish")
		default:
		}
		if cmd == nil {
			return m
		}
		m, cmd = runTestCmd(m, cmd)
		if !m.hasRunningJobs() {
			return m
		}
	}
}

func runTestCmd(m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var next tea.Cmd
		for _, c := range batch {
			var follow tea.Cmd
			m, follow = runTestCmd(m, c)
			if !m.hasRunningJobs() {
				return m, nil
			}
			if follow != nil && next == nil {
				next = follow
			}
		}
		return m, next
	}
	return update(m, msg)
}

func startTestJob(t *testing.T, script string) (Model, tea.Cmd) {
	t.Helper()
	m := testJobModel(script)
	m, cmd := enterCommand(m, "vm start debian")
	return m, cmd
}

func TestCommandJobOutputAndExit(t *testing.T) {
	m, cmd := startTestJob(t, "echo one; echo two")
	m = runJobUntilDone(t, m, cmd)
	if m.mode != modeLogs || m.paneTitle != "machctl vm start debian · exit 0" || !strings.Contains(m.logs, "one") {
		t.Fatalf("pane = %q, logs = %q", m.paneTitle, m.logs)
	}

	m, cmd = startTestJob(t, "exit 3")
	m = runJobUntilDone(t, m, cmd)
	if !m.statusError || !strings.Contains(ansi.Strip(m.status), "✗ machctl vm start debian · exit 3") {
		t.Fatalf("failure status = %q", m.status)
	}

	m, cmd = startTestJob(t, ":")
	m = runJobUntilDone(t, m, cmd)
	if m.mode == modeLogs || !strings.Contains(ansi.Strip(m.status), "✓ machctl vm start debian") {
		t.Fatalf("empty job mode/status = %v/%q", m.mode, m.status)
	}
}

func TestCommandJobPaneControlsAndBuffer(t *testing.T) {
	m, cmd := startTestJob(t, "while :; do echo x; sleep 0.05; done")
	m, cmd = runTestCmd(m, cmd)
	if m.mode != modeLogs {
		t.Fatal("first output did not open pane")
	}
	m, _ = update(m, key("q"))
	if m.mode == modeLogs || !m.hasRunningJobs() {
		t.Fatal("q closed pane or stopped job")
	}
	m, _ = update(m, key("!"))
	if m.mode != modeLogs {
		t.Fatal("! did not reopen pane")
	}
	m, _ = update(m, tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl}))
	if m.hasRunningJobs() {
		m = runJobUntilDone(t, m, cmd)
	}
	if m.hasRunningJobs() {
		t.Fatal("ctrl+c did not stop looping job")
	}

	large := strings.Repeat("x\n", 6000)
	m, cmd = startTestJob(t, "printf '%s' '"+strings.TrimSuffix(large, "\n")+"'")
	m = runJobUntilDone(t, m, cmd)
	if got := len(strings.Split(m.logs, "\n")); got > 5000 {
		t.Fatalf("buffer has %d lines", got)
	}
}

func TestCommandJobFollowAndSmallView(t *testing.T) {
	m, cmd := startTestJob(t, "printf 'one\\ntwo\\nthree\\nfour\\n'")
	m, cmd = runTestCmd(m, cmd)
	if cmd != nil {
		m, cmd = runTestCmd(m, cmd)
	}
	if !m.logFollow {
		t.Fatal("pane did not follow output")
	}
	m, _ = update(m, key("k"))
	if m.logFollow {
		t.Fatal("scrolling up still follows")
	}
	m, _ = update(m, key("G"))
	if !m.logFollow {
		t.Fatal("G did not resume follow")
	}
	m, _ = update(m, tea.WindowSizeMsg{Width: 40, Height: 10})
	_ = m.View()
}

func TestCommandJobLeavesDashboardUsable(t *testing.T) {
	m, cmd := startTestJob(t, "while :; do echo x; sleep 0.05; done")
	m, _ = runTestCmd(m, cmd)
	if _, cmd = update(m, key("j")); cmd != nil {
		t.Fatal("navigation unexpectedly started a command")
	}
	m, _ = update(m, key(":"))
	if m.mode != modeCommand {
		t.Fatal("dashboard did not enter command mode while job ran")
	}
	for _, j := range m.jobs {
		m.interruptJob(j.id)
	}
}

func TestExpandTabs(t *testing.T) {
	if got := expandTabs("1\tab\tc\nx\ty", ""); got != "1       ab      c\nx       y" {
		t.Fatalf("expandTabs = %q", got)
	}
	if got := expandTabs("\tb", "abc"); got != "     b" {
		t.Fatalf("expandTabs continuing a line = %q", got)
	}
}
