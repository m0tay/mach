package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type extraResource struct{ rows []Row }

func (r extraResource) Name() string                                  { return "pods" }
func (r extraResource) Aliases() []string                             { return []string{"k8s"} }
func (r extraResource) Columns() []Column                             { return []Column{{Title: "NAME", Width: 12}} }
func (r extraResource) List(context.Context) ([]Row, error)           { return r.rows, nil }
func (r extraResource) Actions() []Action                             { return nil }
func (r extraResource) Describe(context.Context, Row) (string, error) { return "pod: detail", nil }

func TestResourceEngineViewsAndIndependentTables(t *testing.T) {
	f := &fakeBackend{vms: []VM{{Name: "alpha"}, {Name: "beta"}}}
	m := NewModel(context.Background(), f, "test")
	extra := extraResource{rows: []Row{{ID: "one", Cells: []string{"one"}}, {ID: "two", Cells: []string{"two"}}}}
	m.resources = append(m.resources, extra)
	m.views = append(m.views, viewState{resource: extra, table: newTable("pods", extra.Columns())})
	m, _ = update(m, loadedMsg{vms: f.vms})
	m, _ = update(m, key("j"))
	if got := m.selectedVMName(); got != "beta" {
		t.Fatalf("VM selection = %q", got)
	}

	m, _ = update(m, key(":"))
	for _, c := range "k8s" {
		m, _ = update(m, key(string(c)))
	}
	m, cmd := update(m, special(tea.KeyEnter))
	if cmd == nil {
		t.Fatal("view switch did not refresh")
	}
	if m.current != 1 || m.activeTable().selected != 0 {
		t.Fatalf("view switch current=%d selection=%d", m.current, m.activeTable().selected)
	}
	m, _ = update(m, resourceMsg{index: 1, rows: extra.rows})
	m, _ = update(m, key("j"))
	m, _ = update(m, key(":"))
	for _, c := range "vm" {
		m, _ = update(m, key(string(c)))
	}
	m, _ = update(m, special(tea.KeyEnter))
	if m.current != 0 || m.activeTable().selected != 1 {
		t.Fatal("VM selection was not retained")
	}
	if strings.Contains(m.View().Content, "ambiguous") {
		t.Fatal("unexpected command error")
	}
}

func TestVMResourceErrorAndDescribe(t *testing.T) {
	f := &fakeBackend{err: errors.New("engine stopped")}
	r := newVMResource(f)
	if _, err := r.List(context.Background()); err == nil || err.Error() != "engine stopped" {
		t.Fatal("List error was lost")
	}
	f.err = nil
	f.vms = []VM{{Name: "alpha", Distro: "linux", CPUs: 2, MemoryMiB: 512}}
	rows, err := r.List(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatal("VM list failed")
	}
	detail, err := r.Describe(context.Background(), rows[0])
	if err != nil || !strings.Contains(detail, "name: alpha") || !strings.Contains(detail, "cpus: 2") {
		t.Fatal("describe detail incomplete")
	}
}
