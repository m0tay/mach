package tui

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type fakeBackend struct {
	vms     []VM
	engines []Engine
	err     error
	calls   []string
	logs    string
	logsErr error
}

func (f *fakeBackend) List(context.Context) ([]VM, []Engine, error) { return f.vms, f.engines, f.err }
func (f *fakeBackend) Start(_ context.Context, n string) error {
	f.calls = append(f.calls, "start "+n)
	return nil
}
func (f *fakeBackend) Stop(_ context.Context, n string) error {
	f.calls = append(f.calls, "stop "+n)
	return nil
}
func (f *fakeBackend) Restart(_ context.Context, n string) error {
	f.calls = append(f.calls, "restart "+n)
	return nil
}
func (f *fakeBackend) Delete(_ context.Context, n string) error {
	f.calls = append(f.calls, "delete "+n)
	return nil
}
func (f *fakeBackend) Logs(context.Context, string) (string, error) { return f.logs, f.logsErr }
func (f *fakeBackend) ShellCommand(string) *exec.Cmd                { return nil }

func fixture() (*fakeBackend, Model) {
	f := &fakeBackend{vms: []VM{{Name: "alpha", State: "running", Distro: "ubuntu", CPUs: 2, MemoryMiB: 2048, IP: "1.2.3.4"}, {Name: "system", State: "stopped", System: true}, {Name: "beta", State: "stopped"}}, engines: []Engine{{Name: "docker", State: "running"}}, logs: "one\ntwo\nthree"}
	m := NewModel(context.Background(), f, "1.2.3")
	m, _ = update(m, loadedMsg{vms: f.vms, engines: f.engines})
	return f, m
}
func update(m Model, msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}
func key(s string) tea.KeyPressMsg      { return tea.KeyPressMsg(tea.Key{Text: s, Code: rune(s[0])}) }
func special(code rune) tea.KeyPressMsg { return tea.KeyPressMsg(tea.Key{Code: code}) }
func run(m Model, cmd tea.Cmd) Model    { msg := cmd(); m, _ = update(m, msg); return m }

func TestNavigationAndFilter(t *testing.T) {
	_, m := fixture()
	m, _ = update(m, key("j"))
	if got := m.selectedVMName(); got != "beta" {
		t.Fatalf("got %q", got)
	}
	m, _ = update(m, key("j"))
	if got := m.selectedVMName(); got != "beta" {
		t.Fatalf("bounds got %q", got)
	}
	m, _ = update(m, key("/"))
	m, _ = update(m, key("b"))
	m, _ = update(m, special(tea.KeyEnter))
	if got := m.selectedVMName(); got != "beta" {
		t.Fatalf("filter got %q", got)
	}
	m, _ = update(m, key("/"))
	m, _ = update(m, special(tea.KeyEsc))
	if len(m.visible()) != 1 || m.filter != "b" {
		t.Fatal("escape should cancel to the previous filter")
	}
	m, _ = update(m, special(tea.KeyEsc))
	if len(m.visible()) != 2 || m.filter != "" {
		t.Fatal("list escape should clear filter")
	}
}

func TestLiveFilterSelectionAndIndicator(t *testing.T) {
	_, m := fixture()
	m.selected = 2
	m, _ = update(m, key("/"))
	for _, text := range []string{"a", "l"} {
		m, _ = update(m, key(text))
	}
	if got := len(m.visible()); got != 1 || m.selectedVMName() != "alpha" {
		t.Fatalf("live filter got %d VMs, selected %q", got, m.selectedVMName())
	}
	if !strings.Contains(m.View().Content, "filter: al") {
		t.Fatal("editing filter indicator missing")
	}
	m, _ = update(m, special(tea.KeyEnter))
	if m.mode != modeList || m.filter != "al" || !strings.Contains(m.View().Content, "filter: al (esc clears)") {
		t.Fatal("applied filter state missing")
	}
	m, _ = update(m, special(tea.KeyEsc))
	if len(m.visible()) != 2 {
		t.Fatal("list escape did not clear applied filter")
	}
}

func TestRenderWidthsAndANSITruncation(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	_, m := fixture()
	for _, test := range []struct {
		width  int
		fields []string
	}{
		{120, []string{"CPUS", "MEMORY", "IP"}},
		{60, []string{"CPUS", "MEMORY"}},
		{40, nil},
	} {
		width := test.width
		m, _ = update(m, tea.WindowSizeMsg{Width: width, Height: 24})
		for _, line := range strings.Split(m.View().Content, "\n") {
			if lipgloss.Width(line) > width {
				t.Fatalf("width %d line is %d wide: %q", width, lipgloss.Width(line), line)
			}
		}
		header := strings.Split(m.View().Content, "\n")[1]
		for _, field := range test.fields {
			if !strings.Contains(header, field) {
				t.Fatalf("width %d header missing %s: %q", width, field, header)
			}
		}
		for _, field := range []string{"IP", "MEMORY", "CPUS"} {
			found := false
			for _, want := range test.fields {
				found = found || field == want
			}
			if !found && strings.Contains(header, field) {
				t.Fatalf("width %d header unexpectedly contains %s: %q", width, field, header)
			}
		}
	}
	if got := truncate("\x1b[31mabcdefgh\x1b[0m", 5); got != "\x1b[31mabcd…\x1b[0m" {
		t.Fatalf("ANSI truncation = %q", got)
	}
}
func TestSystemToggleAndDelete(t *testing.T) {
	f, m := fixture()
	m, _ = update(m, key("S"))
	m, _ = update(m, key("j"))
	if got := m.selectedVMName(); got != "system" {
		t.Fatal(got)
	}
	m, _ = update(m, key("D"))
	if !m.statusError || len(f.calls) != 0 {
		t.Fatal("system delete accepted")
	}
	m, _ = update(m, key("k"))
	m, cmd := update(m, key("D"))
	if m.mode != modeConfirmDelete {
		t.Fatal("no confirmation")
	}
	m, _ = update(m, key("n"))
	if len(f.calls) != 0 {
		t.Fatal("delete without y")
	}
	m, cmd = update(m, key("D"))
	m, cmd = update(m, key("y"))
	m = run(m, cmd)
	if got := f.calls[len(f.calls)-1]; got != "delete alpha" {
		t.Fatal(got)
	}
}
func TestActionsAndLogs(t *testing.T) {
	f, m := fixture()
	for _, k := range []string{"s", "x", "r"} {
		var cmd tea.Cmd
		m, cmd = update(m, key(k))
		m = run(m, cmd)
	}
	if got := strings.Join(f.calls, ","); got != "start alpha,stop alpha,restart alpha" {
		t.Fatal(got)
	}
	m, cmd := update(m, key("l"))
	m = run(m, cmd)
	if m.mode != modeLogs || !strings.Contains(m.View().Content, "logs: alpha") {
		t.Fatal("logs not open")
	}
	m, _ = update(m, key("q"))
	if m.mode != modeList {
		t.Fatal("logs not closed")
	}
}
func TestHelpErrorsAndRefreshSelection(t *testing.T) {
	f, m := fixture()
	m, _ = update(m, key("?"))
	if !strings.Contains(m.View().Content, "dashboard help") {
		t.Fatal("help missing")
	}
	m, _ = update(m, key("?"))
	f.err = errors.New("no controller")
	m, _ = update(m, loadedMsg{err: f.err})
	if !strings.Contains(m.View().Content, "no controller") {
		t.Fatal("error missing")
	}
	f.err = nil
	m, _ = update(m, loadedMsg{vms: f.vms})
	m, _ = update(m, key("j"))
	f.vms = []VM{{Name: "beta"}, {Name: "alpha"}}
	m, _ = update(m, loadedMsg{vms: f.vms})
	if got := m.selectedVMName(); got != "beta" {
		t.Fatalf("selection was %q", got)
	}
}
func TestActionErrorIsShown(t *testing.T) {
	f, m := fixture()
	f.err = errors.New("ignored")
	m, _ = update(m, actionMsg{verb: "start", name: "alpha", err: errors.New("cannot start")})
	if !m.statusError || !strings.Contains(m.View().Content, "cannot start") {
		t.Fatal("action error missing from view")
	}
}
func TestViewSmallSizes(t *testing.T) {
	_, m := fixture()
	for _, s := range []struct{ w, h int }{{0, 0}, {20, 5}, {80, 24}, {200, 60}} {
		m, _ = update(m, tea.WindowSizeMsg{Width: s.w, Height: s.h})
		_ = m.View()
	}
	if !strings.Contains(m.View().Content, "mach 1.2.3") {
		t.Fatal("header missing")
	}
	if !strings.Contains(m.View().Content, "move") {
		t.Fatal("hints missing")
	}
}

func TestViewUsesAltScreen(t *testing.T) {
	m := NewModel(context.Background(), nil, "test")
	if !m.View().AltScreen {
		t.Fatal("dashboard must draw on the alternate screen")
	}
}
