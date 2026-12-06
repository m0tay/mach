package tui

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
	if len(m.visible()) != 2 {
		t.Fatal("escape should clear filter")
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
