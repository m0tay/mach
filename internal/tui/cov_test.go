package tui

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func u10Key(code rune, text string) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{Code: code, Text: text})
}

func TestU10CmdlineEdges(t *testing.T) {
	for _, input := range []string{"", " ", "x ", "x\t", `x\`, `"x`, `x'`} {
		_, _ = promptWords(input)
		_ = trailingSpace(input)
	}
	if got, err := splitWords(`x\`); err == nil || got != nil {
		t.Fatalf("unfinished escape = %#v, %v", got, err)
	}
	if !containsFold([]string{"One"}, "one") || containsFold([]string{"One"}, "two") {
		t.Fatal("containsFold mismatch")
	}
	if !equalWords([]string{"A"}, []string{"a"}) || equalWords([]string{"a"}, nil) || equalWords([]string{"a"}, []string{"a", "b"}) {
		t.Fatal("equalWords mismatch")
	}
	if equalWords([]string{"a"}, []string{"b"}) {
		t.Fatal("equalWords accepted different words")
	}
	if got := completionWords("vm create ", cmdlineViews); got != nil {
		t.Fatalf("completion after second word = %#v", got)
	}
	var c completer
	if got, index := c.complete("zzz", cmdlineViews, false); got != "zzz" || index != -1 {
		t.Fatalf("empty completion = %q/%d", got, index)
	}
	if got, index := c.complete("d", cmdlineViews, false); got != "d" || index != -1 {
		t.Fatalf("completion prefix = %q/%d", got, index)
	}
	if got, index := c.complete("d", cmdlineViews, true); got != "docker" || index != 1 {
		t.Fatalf("backward completion = %q/%d", got, index)
	}
	if got := commonPrefix(nil); got != "" {
		t.Fatal(got)
	}
	if got := replaceLastWord("vm ", "ls"); got != "vm ls" {
		t.Fatal(got)
	}
	if got := addCompletionSpace("x ", "y"); got != "x " {
		t.Fatal(got)
	}
	if got := addCompletionSpace("x", "dir/"); got != "x" {
		t.Fatal(got)
	}
	var h history
	if got := h.up("draft"); got != "draft" || h.down() != "" {
		t.Fatal("empty history")
	}
	h.add("")
}

func TestU10TableNavigation(t *testing.T) {
	table := newTable("x", []Column{{Title: "NAME", Width: 5}})
	table.setRows([]Row{{ID: "a", Cells: []string{"a"}}, {ID: "b", Cells: []string{"b"}}})
	table.top()
	table.bottom()
	table.page(-10)
	table.page(10)
	if row, ok := table.selectedRow(); !ok || row.ID != "b" {
		t.Fatalf("table selection = %#v/%v", row, ok)
	}
	_ = table.render(1, 0, nil)
}

func TestU10EveryModeKeyAndRendering(t *testing.T) {
	_, m := fixture()
	m.height = 3
	for _, env := range []string{"1", ""} {
		t.Setenv("NO_COLOR", env)
		for _, size := range []tea.WindowSizeMsg{{Width: 1, Height: 1}, {Width: 10, Height: 3}} {
			m, _ = update(m, size)
			_ = m.View()
		}
	}
	for _, k := range []string{"g", "G", "ctrl+d", "ctrl+u", "R", "esc", "?"} {
		if k == "ctrl+d" || k == "ctrl+u" {
			m, _ = update(m, tea.KeyPressMsg(tea.Key{Code: rune(k[len(k)-1]), Mod: tea.ModCtrl}))
		} else {
			m, _ = update(m, key(k))
		}
	}
	m, _ = update(m, key("?"))
	m, _ = update(m, special(tea.KeyEsc))
	m.mode, m.logs, m.paneTitle, m.logOffset, m.height = modeLogs, "a\nb\nc", "logs", 1, 3
	for _, k := range []string{"j", "down", "k", "up", "g", "G", ":"} {
		m, _ = update(m, key(k))
	}
	m, _ = update(m, key("q"))
	m.mode = modeFilter
	for _, k := range []string{"x", "backspace"} {
		if k == "backspace" {
			m, _ = update(m, special(tea.KeyBackspace))
		} else {
			m, _ = update(m, key(k))
		}
	}
	m, _ = update(m, special(tea.KeyEsc))
	m.mode = modeConfirmDelete
	m.confirm = Action{Label: "delete"}
	m.confirmRow = Row{Cells: []string{"alpha"}}
	m, _ = update(m, key("n"))
	if m.mode != modeList {
		t.Fatal("confirm cancel did not return to list")
	}
	for _, s := range []string{"q", "?", "!"} {
		_, _ = m.handleKey(tea.Key{Text: s, Code: rune(s[0])})
	}
}

func TestU10CommandRoutingAndActions(t *testing.T) {
	_, m := fixture()
	m.shell = Shell{Groups: []string{"vm"}}
	m, _ = enterCommand(m, "   ")
	if m.mode != modeList {
		t.Fatal("empty command did not close")
	}
	m = typeCommand(m, `vm create "oops`)
	m, _ = update(m, special(tea.KeyEnter))
	if !m.statusError || !strings.Contains(m.status, "unclosed quote") {
		t.Fatalf("quote error = %q", m.status)
	}
	m = NewModel(context.Background(), nil, "x")
	m.mode = modeCommand
	m.command = "help"
	m, _ = update(m, special(tea.KeyEnter))
	if !m.help {
		t.Fatal("help command did not open help")
	}
	m.help = false
	m.mode = modeList
	m.jobs = map[int]*commandJob{}
	m.lastJob = 9
	m, _ = update(m, key("!"))
	if m.mode != modeList {
		t.Fatal("empty last job changed mode")
	}

	called := false
	a := Action{Key: "z", Label: "test", Interactive: func(Row) *exec.Cmd { return nil }, Run: func(context.Context, Row) (string, error) {
		called = true
		return "", nil
	}}
	m = fixtureModelWithAction(a)
	m, cmd := update(m, key("z"))
	if cmd == nil {
		t.Fatal("nil interactive action did not fall through")
	}
	msg := cmd()
	if !called || msg == nil {
		t.Fatal("action was not run")
	}
	_, cmd = m.describe(Row{ID: "missing"})
	if cmd == nil {
		t.Fatal("describe command missing")
	}
}

func fixtureModelWithAction(a Action) Model {
	m := NewModel(context.Background(), &fakeBackend{vms: []VM{{Name: "alpha"}}}, "x")
	r := actionResource{action: a}
	m.resources = []Resource{r}
	m.views = []viewState{{resource: r, table: newTable("x", r.Columns())}}
	m.views[0].table.setRows([]Row{{ID: "alpha", Cells: []string{"alpha"}}})
	return m
}

type actionResource struct{ action Action }

func (r actionResource) Name() string                        { return "x" }
func (r actionResource) Aliases() []string                   { return nil }
func (r actionResource) Columns() []Column                   { return []Column{{Title: "NAME", Width: 8}} }
func (r actionResource) List(context.Context) ([]Row, error) { return nil, nil }
func (r actionResource) Actions() []Action                   { return []Action{r.action} }
func (r actionResource) Describe(context.Context, Row) (string, error) {
	return "", errors.New("missing")
}

func TestU10VMResourceAndStatusBranches(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	f := &fakeBackend{vms: []VM{{Name: "alpha", Distro: "linux", State: "running", DiskGiB: 8, Default: true, System: false}}}
	r := newVMResource(f)
	if _, err := r.Describe(context.Background(), Row{ID: "nope"}); err == nil {
		t.Fatal("missing VM was not rejected")
	}
	m := NewModel(context.Background(), f, "x")
	m.views[0].err = errors.New("body")
	if !strings.Contains(m.View().Content, "body") {
		t.Fatal("error body missing")
	}
	if m.stateStyle("starting") == "starting" || m.stateStyle("unknown") != "unknown" {
		t.Fatal("state styles incomplete")
	}
	_ = m.stateStyle("stopped")
}

func TestU10UpdateAndHelpers(t *testing.T) {
	m := NewModel(nil, nil, "x")
	if m.Init() == nil {
		t.Fatal("Init returned nil")
	}
	m, _ = update(m, resourceMsg{index: 99})
	m, _ = update(m, resourceMsg{index: 0, err: errors.New("list failed")})
	m, _ = update(m, resourceMsg{index: 0, rows: []Row{{ID: "a", Cells: []string{"a"}}}})
	m, _ = update(m, actionMsg{verb: "run", name: "a", text: "output"})
	if m.mode != modeLogs {
		t.Fatal("action output did not open logs")
	}
	m.mode = modeList
	m, _ = update(m, clearStatusMsg{})
	m.statusUntil = m.statusUntil.Add(-1)
	m, _ = update(m, clearStatusMsg{})
	m.current = 1
	m.resources = append(m.resources, actionResource{})
	m.views = append(m.views, viewState{resource: m.resources[1], table: newTable("x", m.resources[1].Columns())})
	if _, ok := m.selectedVM(); ok || m.selectedVMName() != "" || m.visible() != nil {
		t.Fatal("non-VM selection returned VM")
	}
	m.current = 0
	m.views[0].table.setRows(nil)
	if _, ok := m.selectedVM(); ok {
		t.Fatal("empty selection returned VM")
	}
	m.mode = modeConfirmDelete
	m.confirm = Action{Label: "delete"}
	m.confirmRow = Row{Cells: []string{"a"}}
	_ = m.bottomLines()
	m.mode = modeCommand
	_ = m.bottomLines()
	m.mode = modeList
	m.status, m.statusError = "bad", true
	_ = m.bottomLines()
	m.status, m.statusError = "ok", false
	_ = m.bottomLines()
	m.filter = "a"
	_ = m.bottomLines()
	if len(m.viewNames()) != len(m.resources) {
		t.Fatal("view names mismatch")
	}
	if !m.shellLine([]string{"-x"}) || m.shellLine([]string{"vm"}) {
		t.Fatal("shell routing mismatch")
	}
	if m.shellLine([]string{"vm", "ls"}) {
		t.Fatal("nil shell group routed")
	}
	job := &commandJob{id: 1, args: []string{"x"}, cmd: exec.Command("true"), output: "out", running: false}
	m.jobs = map[int]*commandJob{1: job}
	m.lastJob = 1
	m, _ = update(m, key("!"))
	if m.mode != modeLogs {
		t.Fatal("last job did not reopen")
	}
	_, _ = m.jobOutput(jobOutputMsg{id: 99, data: "ignored"})
	_, _ = m.jobOutput(jobOutputMsg{id: 1, done: true})
}

func TestU10CommandAndActionFailures(t *testing.T) {
	m := NewModel(context.Background(), nil, "x")
	m.shell = Shell{Command: func([]string) *exec.Cmd { return nil }}
	m.mode = modeCommand
	m.command = "-x"
	m, _ = update(m, special(tea.KeyEnter))
	if !m.statusError {
		t.Fatal("nil command did not report error")
	}
	m.mode = modeCommand
	m.command = "abc"
	m, _ = update(m, special(tea.KeyEsc))
	m.mode = modeCommand
	for _, k := range []tea.KeyPressMsg{special(tea.KeyUp), special(tea.KeyDown), special(tea.KeyBackspace)} {
		m, _ = update(m, k)
	}
	m.mode = modeList
	m.views[0].table.setRows(nil)
	_, _ = m.actionKey("d")
	_, _ = m.actionKey("unknown")
	m.interruptJobs()

	a := Action{Key: "z", Label: "exec", Interactive: func(Row) *exec.Cmd { return exec.Command("true") }}
	m = fixtureModelWithAction(a)
	_, cmd := update(m, key("z"))
	if cmd == nil {
		t.Fatal("interactive command missing")
	}
	if _, cmd = m.describe(Row{ID: "alpha"}); cmd == nil {
		t.Fatal("describe command missing")
	}
	if _, cmd = m.describe(Row{ID: "nope"}); cmd == nil {
		t.Fatal("describe error command missing")
	}
	if _, cmd = m.runAction(Action{Label: "noop", Run: func(context.Context, Row) (string, error) { return "", errors.New("no") }}, Row{ID: "alpha"}); cmd == nil {
		t.Fatal("run action command missing")
	}
	_ = cmd()
	_ = cmd()
}

func TestU10RemainingCoverage(t *testing.T) {
	for _, input := range []string{"x\t", "x\n", `"x\\"`, `x\\ `} {
		_ = trailingSpace(input)
	}
	f := &fakeBackend{vms: []VM{{Name: "a"}}}
	m := NewModel(context.Background(), f, "x")
	load := m.load()
	if msg := load(); msg == nil {
		t.Fatal("load returned nil")
	}
	_ = m.popupCandidates()
	m.command = `"bad`
	_ = m.popupCandidates()
	m.mode = modeCommand
	m.command = "v"
	_ = m.commandLines()
	m.views[0].table.setRows([]Row{{ID: "a", State: "running", Cells: []string{"a"}}})
	if m.selectedVMName() != "a" {
		t.Fatal("selected VM name missing")
	}
	if vm, ok := m.selectedVM(); !ok || vm.Name != "a" {
		t.Fatal("selected VM missing")
	}
	m.syncVM()
	m.views = nil
	m.syncVM()
	_, _ = m.completePrompt("", false)
	_, _ = m.completePrompt("", true)
	for _, s := range []string{"x", "x ", "x\t"} {
		_ = lastPromptWord(s)
	}
	m.jobs = map[int]*commandJob{1: {id: 1, args: []string{"x"}, cmd: exec.Command("true"), running: true}}
	_ = m.bottomLines()
	m.interruptJobs()

	r := newVMResource(f)
	row := Row{ID: "a"}
	for _, a := range r.Actions() {
		if a.Run != nil {
			_, _ = a.Run(context.Background(), row)
		}
		if a.Interactive != nil {
			_ = a.Interactive(row)
		}
	}
	if _, cmd := m.describe(Row{ID: "a"}); cmd != nil {
		_ = cmd()
	}
	job := &commandJob{id: 1, args: []string{"x"}, cmd: exec.Command("true"), running: false}
	m.jobs = map[int]*commandJob{1: job}
	_, _ = m.jobOutput(jobOutputMsg{id: 1, done: true, err: errors.New("done")})
}
