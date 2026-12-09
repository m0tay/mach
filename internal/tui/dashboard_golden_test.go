package tui

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var updateDashGolden = flag.Bool("update-dashboard", false, "rewrite dashboard golden frames")

// TestDashboardGoldenFrames pins the composed screen at the four layout
// classes in a plain and a TERM=dumb theme, and checks every line fits.
func TestDashboardGoldenFrames(t *testing.T) {
	themes := map[string]Theme{
		"plain": plainTheme(),
		"dumb":  NewTheme(Capabilities{Dumb: true}),
	}
	sizes := [][2]int{{80, 24}, {140, 30}, {71, 17}, {39, 9}}
	for themeName, theme := range themes {
		for _, size := range sizes {
			name := fmt.Sprintf("dashboard_%s_%dx%d", themeName, size[0], size[1])
			t.Run(name, func(t *testing.T) {
				work := &scriptedResource{name: "pods", rows: []Row{{ID: "web", Cells: []string{"web"}}}}
				d := readyDash(t, defaultDashFake(), Options{Theme: theme, Resources: []Resource{work}})
				d.resize(size[0], size[1])
				frame := ansi.Strip(d.m.render())
				lines := strings.Split(frame, "\n")
				if len(lines) != size[1] {
					t.Fatalf("%d lines, want %d", len(lines), size[1])
				}
				for i, line := range lines {
					if w := lipgloss.Width(line); w > size[0] {
						t.Fatalf("line %d is %d wide: %q", i, w, line)
					}
				}
				path := filepath.Join("testdata", name+".golden")
				if *updateDashGolden {
					if err := os.WriteFile(path, []byte(frame+"\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					return
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("%v (run with -update-dashboard)", err)
				}
				if got := frame + "\n"; got != string(want) {
					t.Fatalf("frame differs from %s:\n%s", path, got)
				}
			})
		}
	}
}

func TestDashboardColorThemeRenders(t *testing.T) {
	theme := NewTheme(Capabilities{Color: true, Unicode: true})
	d := readyDash(t, defaultDashFake(), Options{Theme: theme})
	d.resize(140, 30)
	if raw := d.m.render(); raw == ansi.Strip(raw) {
		t.Fatal("a color theme must style the frame")
	}
	for _, state := range []string{"running", "stopped", "error", "starting", "unknown"} {
		if theme.State(state) == "" || theme.StateMarker(state) == "" {
			t.Fatalf("state %q renders empty", state)
		}
	}
	for _, f := range []func(string) string{theme.Bold, theme.Dim, theme.Accent, theme.OK, theme.Pending, theme.Error, theme.Selected} {
		if f("x") == "x" {
			t.Fatal("color theme left text unstyled")
		}
	}
}

func TestDashboardPrimaryEnter(t *testing.T) {
	b := defaultDashFake()
	d := readyDash(t, b, Options{})
	d.press("enter") // running default VM: shell handoff
	d.press("j", "enter")
	if d.m.focus != dashboardInspector {
		t.Fatal("enter on a stopped VM focuses the inspector")
	}
	// A resource without a primary declaration falls back to Primary actions.
	res := &scriptedResource{name: "pods", rows: []Row{{ID: "p1", Cells: []string{"p1"}}}, actions: []Action{{
		ID: "open", Key: "o", Label: "open", Primary: true,
		Execute: func(contextT, Row, Values) (ActionResult, error) { return ActionResult{Text: "opened"}, nil },
	}}}
	d = readyDash(t, b, Options{Resources: []Resource{res}})
	d.run(d.m.switchView(d.m.viewIndex("pods")))
	d.settle()
	d.press("enter")
	d.wantScreen("opened")
}

func TestDashboardJobsLifecycle(t *testing.T) {
	shell := Shell{Groups: []string{"vm"}, Command: func(args []string) *exec.Cmd {
		if args[len(args)-1] == "fail" {
			return exec.Command("sh", "-c", "exit 3")
		}
		return exec.Command("sleep", "5")
	}}
	d := readyDash(t, defaultDashFake(), Options{Shell: shell})
	d.press(":")
	d.typeText("vm wait")
	d.press("enter", "esc")
	d.wantScreen("1 job")
	d.press("ctrl+c") // interrupts the running job instead of quitting
	d.advance(time.Second)
	if d.quit {
		t.Fatal("ctrl+c with a running job must not quit")
	}
	d.press(":")
	d.typeText("vm fail")
	d.press("enter", "esc")
	d.advance(time.Second)
	d.settle()
	d.wantScreen("job exited 3")

	// A failing stream and an interactive finish surface errors and refresh.
	d.send(interactiveDoneMsg{err: errors.New("shell lost")})
	d.settle()
	d.wantScreen("shell lost")
	d.send(jobsKillMsg{id: 99})
}

func TestDashboardStatusVariants(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.m.views[0].loading = true
	d.wantScreen("LOADING")
	d.m.views[0].loading = false
	d.m.views[0].lastSuccessful = time.Time{}
	d.wantScreen("waiting for controller")

	id := d.m.operations.start(Operation{Resource: "debian"}, "start debian", true)
	d.wantScreen("start debian")
	d.m.operations.complete(id, errors.New("refused"))
	d.wantScreen("start debian")
	if formatElapsed(65*time.Second) != "01:05" {
		t.Fatal("formatElapsed")
	}
	if lipgloss.Width(spread("left", "right", 3)) > 3 {
		t.Fatal("spread truncates when there is no room")
	}
	if at(nil, 3) != "" || dropLastRune("") != "" || dropLastRune("añ") != "a" {
		t.Fatal("helpers")
	}
	if dashboardViewLabel("") != "" || dashboardViewLabel("pods") != "Pods" || dashboardViewLabel("dns") != "DNS" {
		t.Fatal("labels")
	}
	if d.m.viewIndex("nope") != -1 || d.m.switchView(-1) != nil {
		t.Fatal("unknown view")
	}
	// A huge overlay is clipped to the body.
	body := overlayBox(make([]string, 3), strings.Repeat("x\n", 20), 30, NewTheme(Capabilities{}))
	if len(body) != 3 {
		t.Fatal("overlay grew the body")
	}
}

type pollingResource struct {
	scriptedResource
	lists int
}

func (r *pollingResource) List(ctx contextT) ([]Row, error) {
	r.lists++
	return r.scriptedResource.List(ctx)
}
func (*pollingResource) RefreshPolicy() RefreshPolicy {
	return RefreshPolicy{VisibleEvery: 2 * time.Second}
}

func TestDashboardVisiblePolling(t *testing.T) {
	res := &pollingResource{scriptedResource: scriptedResource{name: "pods", rows: []Row{{ID: "p1", Cells: []string{"p1"}}}}}
	d := readyDash(t, defaultDashFake(), Options{Resources: []Resource{res}})
	d.run(d.m.switchView(d.m.viewIndex("pods")))
	d.settle()
	before := res.lists
	d.advance(2 * time.Second)
	d.advance(dashboardInvalidateDelay)
	if res.lists <= before {
		t.Fatalf("visible view not polled: %d -> %d", before, res.lists)
	}
}

func TestDashboardEventFilterRows(t *testing.T) {
	r := newEventResource()
	r.SetEvents([]Event{{Sequence: 1, Kind: "machine.started"}, {Sequence: 2, Kind: "engine.stopped"}})
	r.Append(Event{Sequence: 3, Kind: "engine.started"})
	r.Append(Event{})
	r.SetFilter("engine")
	if rows, _ := r.List(t.Context()); len(rows) != 2 {
		t.Fatalf("appended rows = %v", rows)
	}
	r.SetFilter("stopped")
	if rows, _ := r.List(t.Context()); len(rows) != 1 || rows[0].ID != "2" {
		t.Fatalf("filtered rows = %v", rows)
	}
}
