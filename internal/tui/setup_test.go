package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func setupKey(m SetupModel, key string) SetupModel {
	var msg tea.KeyPressMsg
	switch key {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "down":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		msg = tea.KeyPressMsg{Code: tea.KeyLeft}
	default:
		msg = tea.KeyPressMsg{Code: rune(key[0]), Text: key}
	}
	next, _ := m.Update(msg)
	return next.(SetupModel)
}

func testSetupDefaults() SetupChoices {
	return SetupChoices{Distro: "debian", CPUs: 2, MemoryMiB: 2048, DiskGiB: 20, Rosetta: true, CreateVM: true}
}

func TestSetupEnterAcceptsDefaults(t *testing.T) {
	m := NewSetupModel(SetupOptions{Defaults: testSetupDefaults()})
	m = setupKey(m, "enter")
	if r := m.Result(); !r.Accepted || r.Choices != testSetupDefaults() {
		t.Fatalf("result = %+v", r)
	}
}

func TestSetupCancelKeys(t *testing.T) {
	for _, key := range []string{"esc", "q"} {
		m := NewSetupModel(SetupOptions{Defaults: testSetupDefaults()})
		m = setupKey(m, "c")
		m = setupKey(m, "down")
		m = setupKey(m, key)
		if m.Result().Accepted {
			t.Fatalf("%s must cancel", key)
		}
	}
}

func TestSetupCustomizeWalk(t *testing.T) {
	m := NewSetupModel(SetupOptions{Defaults: testSetupDefaults()})
	m = setupKey(m, "c")
	m = setupKey(m, "down") // distro: ubuntu
	m = setupKey(m, "enter")
	for range 3 { // cpus, memory, disk unchanged
		m = setupKey(m, "enter")
	}
	m = setupKey(m, "y")     // share /Users
	m = setupKey(m, "enter") // rosetta stays
	m = setupKey(m, "enter") // dns stays
	m = setupKey(m, "y")     // docker
	m = setupKey(m, "n")     // builder
	m = setupKey(m, "n")     // create VM
	if m.phase != setupSummary {
		t.Fatalf("phase = %v, want summary", m.phase)
	}
	if m.Result().Accepted {
		t.Fatal("not accepted before the summary is confirmed")
	}
	m = setupKey(m, "enter")
	want := testSetupDefaults()
	want.Distro, want.ShareUsers, want.Docker, want.CreateVM = "ubuntu", true, true, false
	if r := m.Result(); !r.Accepted || r.Choices != want {
		t.Fatalf("result = %+v, want %+v", r.Choices, want)
	}
}

func TestSetupBackAndManaged(t *testing.T) {
	m := NewSetupModel(SetupOptions{Defaults: testSetupDefaults(), Managed: map[string]bool{SetupDistro: true, SetupRosetta: true}})
	m = setupKey(m, "c")
	if m.steps[m.index].id != SetupCPUs {
		t.Fatalf("managed distro must be skipped, at %s", m.steps[m.index].id)
	}
	m = setupKey(m, "left")
	if m.phase != setupWelcome {
		t.Fatalf("back from the first question = %v", m.phase)
	}
	if !strings.Contains(m.View().Content, "managed by nix-darwin") {
		t.Fatal("welcome must say which settings are managed")
	}
}

func TestSetupPreselectsCurrentDefault(t *testing.T) {
	d := testSetupDefaults()
	d.CPUs, d.Distro = 3, "fedora"
	m := NewSetupModel(SetupOptions{Defaults: d})
	if m.Choices() != d {
		t.Fatalf("choices = %+v", m.Choices())
	}
	empty := NewSetupModel(SetupOptions{})
	if empty.Choices().Distro != "debian" {
		t.Fatalf("distro preselect = %q", empty.Choices().Distro)
	}
}
