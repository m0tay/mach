package tui

import "testing"

func TestDashboardWarnsAboutMissingDefault(t *testing.T) {
	b := defaultDashFake()
	b.machines[0].Default = false
	b.defaultProblem = `default machine "ghost" no longer exists; choose another with 'machctl vm default NAME'`
	d := readyDash(t, b, Options{})
	d.wantScreen(`default machine "ghost" no longer exists`)

	// "*" sets a new default; the warning then clears on the next load.
	d.press("*")
	if !b.called("default debian") {
		t.Fatalf("make default not called: %v", b.calls)
	}
}

func TestDashboardBrokenVMIsListedAndLocked(t *testing.T) {
	b := defaultDashFake()
	b.machines = append(b.machines, Machine{Name: "zz-broken", State: "broken", Problem: "parse machine.yaml: bad"})
	d := readyDash(t, b, Options{})
	d.wantScreen("zz-broken", "zz-broken is broken: parse machine.yaml: bad")
	d.press("G", "s")
	d.wantScreen("VM is broken")
	if b.called("start zz-broken") {
		t.Fatal("a broken VM must not start")
	}
	d.advance(dashboardDetailDelay)
	if text := d.m.inspector.text; text != "name: zz-broken\nstate: broken\nproblem: parse machine.yaml: bad" {
		t.Fatalf("inspector = %q", text)
	}
	d.wantScreen("state: broken")
}
