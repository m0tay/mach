package tui

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func readyDash(t *testing.T, backend *dashFake, opts Options) *dashDriver {
	t.Helper()
	if opts.Theme == (Theme{}) {
		opts.Theme = plainTheme()
	}
	d := newDashDriver(t, backend, opts)
	d.advance(dashboardDetailDelay)
	return d
}

func TestDashboardLoadsViewsAndInspector(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.wantScreen("MACH 1.0.0", "debian (default)", "nabo", "architecture: aarch64", "READY", "live")

	d.press("j")
	d.advance(dashboardDetailDelay)
	d.wantScreen("distro: ubuntu")
	d.press("k", "G", "g", "ctrl+d", "ctrl+u")
	d.advance(dashboardDetailDelay)
	d.wantScreen("distro: debian")

	d.press("2")
	d.advance(dashboardDetailDelay)
	d.wantScreen("[2 Networks]", "dev", "shared")
	d.press("3")
	d.wantScreen("[3 Engines]", "docker")
	d.press("4")
	d.wantScreen("[4 Events]")
	d.press("1")
	d.wantScreen("[1 VMs]", "debian (default)")
}

func TestDashboardFocusAndInspectorScroll(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.press("tab")
	if d.m.focus != dashboardInspector {
		t.Fatalf("focus = %v", d.m.focus)
	}
	d.wantScreen("j/k scroll", "tab focus")
	d.press("j", "k", "G", "g", "ctrl+d", "ctrl+u", "down", "up")
	d.press("shift+tab")
	if d.m.focus != dashboardList {
		t.Fatalf("focus = %v", d.m.focus)
	}
	d.press("i")
	if d.m.focus != dashboardInspector || d.m.detailOnly {
		t.Fatalf("i: focus=%v detailOnly=%v", d.m.focus, d.m.detailOnly)
	}
	d.press("h", "l", "left", "right")

	// Wide layout adds the navigation rail as a focus stop.
	d.resize(140, 30)
	d.m.focus = dashboardList
	d.press("shift+tab")
	if d.m.focus != dashboardNavigation {
		t.Fatalf("wide focus = %v", d.m.focus)
	}
	d.wantScreen("NAVIGATION ●", "Compute", "› VMs")
	d.press("j")
	d.wantScreen("› Networks")
	d.press("k")
	d.wantScreen("› VMs")
}

func TestDashboardDetailOnlyLayout(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.resize(60, 16)
	d.press("i")
	if !d.m.detailOnly {
		t.Fatal("small terminal should open the inspector alone")
	}
	d.wantScreen("architecture: aarch64")
	d.press("esc")
	if d.m.detailOnly || d.m.focus != dashboardList {
		t.Fatal("esc should return to the list")
	}
	d.press("tab")
	if !d.m.detailOnly {
		t.Fatal("tab to the inspector should go detail-only")
	}
	d.resize(100, 30)
	if d.m.detailOnly {
		t.Fatal("growing the terminal leaves detail-only")
	}
}

func TestDashboardFilter(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.press("/")
	d.wantScreen("type to filter")
	d.typeText("nab")
	d.wantScreen("filter: nab")
	d.press("backspace", "b", "enter")
	d.rejectScreen("debian (default)")
	d.press("esc")
	d.wantScreen("debian (default)")
	d.press("/")
	d.typeText("x")
	d.press("esc")
	if d.m.filtering || d.m.filter != "" {
		t.Fatal("esc in filter mode clears it")
	}
	d.press("/", "enter", "/", "ctrl+d", "enter")
}

func TestDashboardHelpOverlay(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.press("?")
	d.wantScreen("Help", "j/k scroll")
	d.press("j", "k", "down", "up", "esc")
	if d.m.overlays.len() != 0 {
		t.Fatal("esc closes help")
	}
	d.press("?", "?")
	if d.m.overlays.len() != 0 {
		t.Fatal("? toggles help")
	}
}

func TestDashboardActionPalette(t *testing.T) {
	b := defaultDashFake()
	d := readyDash(t, b, Options{})
	d.press("j", "a")
	d.wantScreen("Actions", "type search", "unavailable: VM is not running")
	d.press("down", "up", "ctrl+n", "ctrl+p")
	d.typeText("stx")
	d.press("backspace", "a")
	d.press("enter")
	if !b.called("start nabo") {
		t.Fatalf("palette start not called: %v", b.calls)
	}
	d.wantScreen("start done")

	// A disabled action reports why instead of running.
	d.press("a")
	d.typeText("shell")
	d.press("enter")
	d.wantScreen("VM is not running")
	d.press("esc", "a")
	d.typeText("zzzz")
	d.press("enter", "esc")
	if d.m.overlays.len() != 0 {
		t.Fatal("palette should close")
	}
}

func TestDashboardDisabledKeyAndNotificationExpiry(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.press("j", "x")
	d.wantScreen("~ stop: VM is not running")
	d.advance(5 * time.Second)
	d.rejectScreen("VM is not running")
}

func TestDashboardFormAction(t *testing.T) {
	b := defaultDashFake()
	d := readyDash(t, b, Options{})
	d.press("c")
	if _, ok := d.m.overlays.top().(*formModel); !ok {
		t.Fatal("clone opens a form")
	}
	d.wantScreen("enter clone", "esc cancel")
	d.press("enter") // required field empty: stays open
	if d.m.overlays.len() != 1 {
		t.Fatal("invalid form must stay open")
	}
	d.typeText("copyx")
	d.press("backspace", "tab", "shift+tab", "down", "up", "enter")
	if !b.called("clone debian copy") {
		t.Fatalf("clone not called: %v", b.calls)
	}
	d.press("c", "esc")
	if d.m.overlays.len() != 0 || d.m.pending.action.ID != "" {
		t.Fatal("esc cancels the form")
	}
}

func TestDashboardTypedConfirmation(t *testing.T) {
	b := defaultDashFake()
	d := readyDash(t, b, Options{})
	d.press("j", "D")
	d.wantScreen("type the name")
	d.press("enter") // nothing typed: not approved
	if d.m.overlays.len() != 1 {
		t.Fatal("unapproved confirmation stays open")
	}
	d.typeText("nabX")
	d.press("backspace", "o", "enter")
	if !b.called("delete nabo") {
		t.Fatalf("delete not called: %v", b.calls)
	}
	d.press("D", "esc")
	if b.called("delete debian") {
		t.Fatal("esc must cancel")
	}
}

func TestDashboardDefaultNoConfirmation(t *testing.T) {
	b := defaultDashFake()
	res := &scriptedResource{name: "pods", rows: []Row{{ID: "p1", Cells: []string{"p1"}}}, actions: []Action{{
		ID: "kill", Key: "K", Label: "kill", Confirm: true,
		Run: func(_ contextT, row Row) (string, error) { b.record("kill " + row.ID); return "", nil },
	}}}
	d := readyDash(t, b, Options{Resources: []Resource{res}})
	d.run(d.m.switchView(d.m.viewIndex("pods")))
	d.settle()
	d.press("K")
	d.wantScreen("y confirm")
	d.press("n")
	if d.m.overlays.len() != 0 || b.called("kill p1") {
		t.Fatal("n declines")
	}
	d.press("K", "enter") // default No
	if b.called("kill p1") {
		t.Fatal("enter alone must not confirm")
	}
	d.press("y", "enter")
	if !b.called("kill p1") {
		t.Fatalf("y then enter runs it: %v", b.calls)
	}
	d.press("K", "backspace", "esc")
}

func TestDashboardActionResults(t *testing.T) {
	b := defaultDashFake()
	stream := &dashText{chunks: []string{"line one\n", "line two\n"}}
	res := &scriptedResource{name: "pods", rows: []Row{{ID: "p1", Cells: []string{"p1"}}}, actions: []Action{
		{ID: "text", Key: "T", Label: "describe", Execute: func(contextT, Row, Values) (ActionResult, error) {
			return ActionResult{Text: "hello text"}, nil
		}},
		{ID: "stream", Key: "S", Label: "tail", Execute: func(contextT, Row, Values) (ActionResult, error) {
			return ActionResult{Stream: stream}, nil
		}},
		{ID: "fail", Key: "F", Label: "break", Execute: func(contextT, Row, Values) (ActionResult, error) {
			return ActionResult{}, errors.New("boom")
		}},
		{ID: "exec", Key: "E", Label: "attach", Execute: func(contextT, Row, Values) (ActionResult, error) {
			return ActionResult{Exec: exec.Command("true")}, nil
		}},
		{ID: "inter", Key: "I", Label: "shell", Interactive: func(Row) *exec.Cmd { return exec.Command("true") }},
	}}
	d := readyDash(t, b, Options{Resources: []Resource{res}})
	d.run(d.m.switchView(d.m.viewIndex("pods")))
	d.settle()

	d.press("T")
	d.wantScreen("hello text", "f follow")
	d.press("j", "k", "G", "g", "f", "esc")
	if d.m.outputVisible {
		t.Fatal("esc closes the output pane")
	}
	d.press("S")
	d.advance(time.Second)
	d.wantScreen("line one", "line two")
	d.press("ctrl+c", "q")
	d.press("!")
	if !d.m.outputVisible {
		t.Fatal("! reopens the last output")
	}
	d.press("esc")

	d.press("F")
	d.wantScreen("! break failed: boom")
	d.press("E", "I")
}

func TestDashboardCommandLine(t *testing.T) {
	ran := []string{}
	shell := Shell{
		Groups: []string{"vm", "system"},
		Complete: func(_ contextT, args []string) []Completion {
			return []Completion{{Value: "list", Args: "[--all]", Desc: "list VMs"}}
		},
		Usage: func(args []string) string { return "machctl vm list" },
		Command: func(args []string) *exec.Cmd {
			ran = append(ran, strings.Join(args, " "))
			return exec.Command("printf", "ran-ok")
		},
		Risk: func(args []string) Danger {
			if len(args) > 1 && args[1] == "delete" {
				return DangerConfirm
			}
			return DangerNone
		},
	}
	d := readyDash(t, defaultDashFake(), Options{Shell: shell})

	d.press(":")
	d.typeText("vm ")
	d.wantScreen(":vm", "list", "list VMs", "usage: machctl vm list")
	d.typeText("list")
	d.press("enter")
	d.advance(time.Second)
	if len(ran) != 1 || ran[0] != "vm list" {
		t.Fatalf("ran = %v", ran)
	}
	d.wantScreen("ran-ok")
	d.press("esc")

	// A risky raw command needs confirmation.
	d.press(":")
	d.typeText("vm delete nabo")
	d.press("enter")
	d.wantScreen("y confirm")
	d.press("y", "enter")
	d.advance(time.Second)
	if len(ran) != 2 {
		t.Fatalf("confirmed raw command not run: %v", ran)
	}
	d.press("esc")

	// View switching, history, completion, cancel, errors, builtins.
	d.press(":")
	d.typeText("net")
	d.press("tab", "enter")
	d.wantScreen("[2 Networks]")
	d.press(":", "up", "down", "esc")
	if d.m.command {
		t.Fatal("esc leaves command mode")
	}
	d.press(":")
	d.typeText("nosuchview")
	d.press("enter")
	d.wantScreen("! ")
	d.press(":")
	d.typeText(`"open`)
	d.press("enter", ":", "enter")
	d.press(":")
	d.typeText("help")
	d.press("enter")
	if _, ok := d.m.overlays.top().(*helpModel); !ok {
		t.Fatal(":help opens help")
	}
	d.press("esc", ":")
	d.typeText("quit")
	d.press("enter")
	if !d.quit {
		t.Fatal(":quit quits")
	}
}

func TestDashboardCommandWithoutShell(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{Shell: Shell{Groups: []string{"vm"}}})
	d.press(":")
	d.typeText("vm list")
	d.press("enter")
	d.wantScreen("machctl commands are unavailable here")
}

func TestDashboardEventsStream(t *testing.T) {
	b := defaultDashFake()
	d := readyDash(t, b, Options{})
	s := b.stream(0)
	s.ch <- Event{Sequence: 1, OccurredAt: dashEpoch, Kind: "machine.started", Resource: "debian"}
	s.ch <- Event{Sequence: 1, OccurredAt: dashEpoch, Kind: "machine.started", Resource: "debian"}
	s.ch <- Event{Sequence: 2, OccurredAt: dashEpoch, Kind: "engine.stopped", Resource: "docker"}
	d.settle()
	if len(d.m.events) != 2 || d.m.eventCursor != 2 {
		t.Fatalf("events=%d cursor=%d", len(d.m.events), d.m.eventCursor)
	}
	d.advance(dashboardInvalidateDelay)
	d.press("4")
	d.wantScreen("machine.started", "engine.stopped")

	// A stream failure reconnects from the cursor.
	s.fail(errors.New("stream reset"))
	d.settle()
	d.wantScreen("events reconnecting")
	d.advance(dashboardReconnectDelays[0])
	if len(b.streams) != 2 || !d.m.eventConnected {
		t.Fatalf("streams=%d connected=%v", len(b.streams), d.m.eventConnected)
	}

	// The event list keeps the most recent entries only.
	for i := uint64(3); i < 3+dashboardEventLimit+10; i++ {
		d.send(dashboardEventMsg{event: Event{Sequence: i, Kind: "worker.tick"}, at: dashEpoch})
	}
	if len(d.m.events) != dashboardEventLimit {
		t.Fatalf("events = %d", len(d.m.events))
	}
	b.stream(1).Close()
	d.settle()
}

func TestDashboardEventOpenFailureReconciles(t *testing.T) {
	b := defaultDashFake()
	b.watchErr = errors.New("no events")
	d := readyDash(t, b, Options{})
	d.wantScreen("events reconnecting", "[!] controller")
	d.advance(dashboardReconcileDelay)
	d.advance(dashboardInvalidateDelay)
	if d.m.eventConnected {
		t.Fatal("still failing")
	}
	b.mu.Lock()
	b.watchErr = nil
	b.mu.Unlock()
	d.advance(time.Minute)
	if !d.m.eventConnected {
		t.Fatal("reconnect after the error clears")
	}
	d.send(dashboardReconcileMsg{generation: 0})
	d.send(dashboardReconnectMsg{generation: 0})
}

func TestDashboardLoadErrorAndRefresh(t *testing.T) {
	b := defaultDashFake()
	b.listErr = errors.New("controller unavailable")
	d := readyDash(t, b, Options{})
	d.wantScreen("controller unavailable")
	b.mu.Lock()
	b.listErr = nil
	b.mu.Unlock()
	d.press("R")
	d.advance(dashboardInvalidateDelay)
	d.advance(dashboardDetailDelay)
	d.wantScreen("debian (default)", "READY")
}

func TestDashboardDetailError(t *testing.T) {
	b := defaultDashFake()
	b.getErr = errors.New("gone")
	d := readyDash(t, b, Options{})
	d.wantScreen("Unable to load details: gone")
}

func TestDashboardEmptyState(t *testing.T) {
	b := defaultDashFake()
	b.machines = nil
	d := readyDash(t, b, Options{})
	d.wantScreen("No VMs yet", "Press n to create your first VM")
	d.press("enter", "a", "esc", "x")
}

func TestDashboardSplashAndQuit(t *testing.T) {
	theme := NewTheme(Capabilities{Unicode: true, Motion: true})
	b := defaultDashFake()
	clock := NewManualClock(dashEpoch)
	m := newDashboardModel(t.Context(), b, "1.0.0", Options{Theme: theme, Clock: clock})
	if !strings.Contains(m.render(), "Linux VMs for Apple Silicon") {
		t.Fatalf("splash missing:\n%s", m.render())
	}
	model, _ := m.Update(dashboardSplashMsg{at: dashEpoch.Add(200 * time.Millisecond)})
	model, _ = model.(dashboardModel).Update(dashKey("1"))
	if model.(dashboardModel).splash.visible() {
		t.Fatal("a key dismisses the splash")
	}
	d := readyDash(t, b, Options{})
	d.press("ctrl+c")
	if !d.quit {
		t.Fatal("ctrl+c quits when no job runs")
	}
	if got := (dashboardModel{}).render(); got != "" {
		t.Fatal("zero size renders nothing")
	}
	if v := d.m.View(); !v.AltScreen {
		t.Fatal("dashboard uses the alternate screen")
	}
}

func TestDashboardStaleMessagesIgnored(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	before := d.screen()
	for _, msg := range []any{
		dashboardLoadMsg{index: 99}, dashboardLoadMsg{index: 0, generation: 999},
		dashboardDetailDelayMsg{index: 5}, dashboardDetailMsg{index: 0, generation: 999},
		dashboardDetailMsg{index: 0, generation: d.m.views[0].detail, rowID: "other"},
		dashboardPollMsg{index: 3}, dashboardInvalidateMsg{index: 42},
		dashboardNotificationMsg{generation: 99},
	} {
		d.send(msg)
	}
	d.settle()
	if d.screen() != before {
		t.Fatal("stale messages changed the screen")
	}
	if d.m.invalidate(-1) != nil || d.m.pollCommand(-1) != nil || d.m.loadCommand(-1, 0) != nil {
		t.Fatal("out-of-range helpers return nil")
	}
	d.m.views[1].loading = true
	if d.m.invalidate(1) != nil || !d.m.views[1].pending {
		t.Fatal("a loading view should mark pending")
	}
	d.send(dashboardInvalidateMsg{index: 1})
}
