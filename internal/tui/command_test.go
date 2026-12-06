package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type commandTestResource struct {
	name    string
	aliases []string
}

func (r commandTestResource) Name() string                                  { return r.name }
func (r commandTestResource) Aliases() []string                             { return r.aliases }
func (r commandTestResource) Columns() []Column                             { return []Column{{Title: "NAME", Width: 10}} }
func (r commandTestResource) List(context.Context) ([]Row, error)           { return nil, nil }
func (r commandTestResource) Actions() []Action                             { return nil }
func (r commandTestResource) Describe(context.Context, Row) (string, error) { return "", nil }

func commandModel(execFn func([]string) (string, error)) Model {
	m := NewModel(context.Background(), nil, "test")
	r := commandTestResource{name: "containers", aliases: []string{"docker"}}
	m.resources = append(m.resources, r)
	m.views = append(m.views, viewState{resource: r, table: newTable(r.Name(), r.Columns())})
	m.commands = []Command{
		{Path: []string{"docker", "start"}, Usage: "docker start [CONTAINER]", Desc: "start a container", Args: func(context.Context, int) []string { return []string{"alpha", "beta"} }},
		{Path: []string{"vm", "start"}, Usage: "vm start [MACHINE]", Desc: "start a VM", Args: func(context.Context, int) []string { return []string{"debian", "fedora"} }},
	}
	m.exec = func(_ context.Context, args []string) (string, error) { return execFn(args) }
	return m
}

func enterCommand(m Model, input string) (Model, tea.Cmd) {
	m, _ = update(m, key(":"))
	for _, r := range input {
		m, _ = update(m, key(string(r)))
	}
	return update(m, special(tea.KeyEnter))
}

func TestCommandPromptAndExecution(t *testing.T) {
	var got []string
	m := commandModel(func(args []string) (string, error) { got = args; return "started", nil })
	m, _ = enterCommand(m, "docker")
	if m.current != 1 || len(got) != 0 {
		t.Fatalf("docker view = %d, exec = %#v", m.current, got)
	}
	m, cmd := enterCommand(m, "docker start")
	m = run(m, cmd)
	if strings.Join(got, " ") != "docker start" || m.mode != modeLogs || !strings.Contains(m.logs, "started") {
		t.Fatalf("exec = %#v, mode=%d, logs=%q", got, m.mode, m.logs)
	}

	m = commandModel(func(args []string) (string, error) { got = args; return "", nil })
	m, cmd = enterCommand(m, "vm start debian")
	if !strings.Contains(m.View().Content, "running: machctl vm start debian") {
		t.Fatal("running status missing")
	}
	m = run(m, cmd)
	if strings.Join(got, " ") != "vm start debian" || !strings.Contains(m.View().Content, "done") {
		t.Fatalf("args=%#v, view=%q", got, m.View().Content)
	}

	m = commandModel(func(args []string) (string, error) { return "partial", errors.New("failed") })
	m, cmd = enterCommand(m, "docker start")
	m = run(m, cmd)
	if m.mode != modeLogs || !strings.Contains(m.logs, "partial\nfailed") || !strings.Contains(m.paneTitle, "failed") {
		t.Fatal("error pane missing")
	}
}

func TestCommandPromptBottomAndCompletion(t *testing.T) {
	m := commandModel(func([]string) (string, error) { return "", nil })
	m.mode, m.command = modeCommand, "docker "
	m, _ = update(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	lines := strings.Split(m.View().Content, "\n")
	if !strings.HasSuffix(lines[len(lines)-1], ": docker ") || !strings.Contains(lines[len(lines)-2], "start") {
		t.Fatalf("bottom prompt = %#v", lines[len(lines)-2:])
	}
	var c completer
	if got, _ := c.complete("docker ", m.viewNames(), false, m.commands); got != "docker start" {
		t.Fatalf("verb completion = %q", got)
	}
	c.reset()
	if got, _ := c.complete("vm start d", m.viewNames(), false, m.commands); got != "vm start debian" {
		t.Fatalf("arg completion = %q", got)
	}
	c.reset()
	if got, _ := c.complete("vm start de", m.viewNames(), false, m.commands); got != "vm start debian" {
		t.Fatalf("prefix completion = %q", got)
	}
}

func TestArgPopupAfterVerb(t *testing.T) {
	calls := 0
	cmds := cacheArgs([]Command{
		{Path: []string{"config", "get"}, Args: func(context.Context, int) []string { calls++; return []string{"rosetta", "dns.enabled"} }},
		{Path: []string{"config", "list"}},
	})
	for range 3 {
		got := completionCandidates("config get ", nil, cmds)
		if len(got) != 2 || got[0].Text != "rosetta" {
			t.Fatalf("candidates = %#v, want config keys", got)
		}
	}
	if calls != 1 {
		t.Fatalf("Args called %d times, want 1 (cached)", calls)
	}
}
