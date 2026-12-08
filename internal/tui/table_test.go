package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestTableColumns(t *testing.T) {
	columns := []Column{{"NAME", 20, 0}, {"STATE", 12, 1}, {"DETAIL", 20, 3}, {"EXTRA", 20, 2}}
	for _, test := range []struct {
		width int
		want  string
	}{
		{120, "NAME STATE DETAIL EXTRA"},
		{60, "NAME STATE EXTRA"},
		{40, "NAME STATE"},
	} {
		t.Run(test.want, func(t *testing.T) {
			got := tTableTitles(newTable("things", columns).visibleColumns(test.width))
			if got != test.want {
				t.Fatalf("columns at %d: got %q, want %q", test.width, got, test.want)
			}
		})
	}
}

func TestTablePaneStatesAndFocus(t *testing.T) {
	table := newTable("VMs", []Column{{"NAME", 12, 0}, {"STATE", 12, 0}})
	area := rect{Width: 30, Height: 5}
	plain := NewTheme(Capabilities{})
	table.setLoadError(errors.New("controller unavailable"), time.Time{})
	lines := table.renderWithTheme(area, plain, "VMs", true, time.Time{}, EmptyState{})
	if got := ansi.Strip(lines[0]); got != "VMs [focus]" {
		t.Fatalf("focused title = %q", got)
	}
	if !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "Unable to load") {
		t.Fatalf("first load error = %#v", lines)
	}
	table.setRows([]Row{{ID: "alpha", Cells: []string{"alpha", "running"}}})
	table.setLoadError(errors.New("offline"), time.Unix(100, 0))
	lines = table.renderWithTheme(area, plain, "VMs", false, time.Unix(105, 0), EmptyState{})
	if !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "STALE · 5s ago") {
		t.Fatalf("stale rows = %#v", lines)
	}
	table.setRows(nil)
	lines = table.renderWithTheme(area, plain, "VMs", false, time.Time{}, EmptyState{Title: "No VMs yet", NextAction: "n creates one"})
	if got := ansi.Strip(lines[1]); got != "No VMs yet" {
		t.Fatalf("empty state = %#v", lines)
	}
	table.setFilter("missing")
	lines = table.renderWithTheme(area, plain, "VMs", false, time.Time{}, EmptyState{Title: "No VMs yet"})
	if got := ansi.Strip(lines[1]); got != `No matches for "missing"` {
		t.Fatalf("filter state = %q", got)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > area.Width {
			t.Fatalf("line too wide: %q", line)
		}
	}
}

func TestTableSelectionAndFilter(t *testing.T) {
	table := newTable("things", []Column{{"NAME", 10, 0}})
	table.setRows([]Row{{ID: "a", Cells: []string{"alpha"}}, {ID: "b", Cells: []string{"beta"}}})
	table.move(1)
	table.setRows([]Row{{ID: "b", Cells: []string{"beta"}}, {ID: "c", Cells: []string{"charlie"}}})
	if row, _ := table.selectedRow(); row.ID != "b" {
		t.Fatalf("selection changed to %q", row.ID)
	}
	table.setFilter("char")
	if row, _ := table.selectedRow(); row.ID != "c" {
		t.Fatalf("filtered selection is %q", row.ID)
	}
	table.setFilter("missing")
	if _, ok := table.selectedRow(); ok {
		t.Fatal("expected no filtered selection")
	}
}

func TestTableScrollingANSIAndWidth(t *testing.T) {
	table := newTable("things", []Column{{"NAME", 8, 0}, {"STATE", 20, 0}})
	table.setRows([]Row{{ID: "a", Cells: []string{"a", "running"}}, {ID: "b", Cells: []string{"b", "a very long state"}}, {ID: "c", Cells: []string{"c", "stopped"}}})
	table.move(2)
	lines := table.render(12, 2, func(s string) string { return "\x1b[31m" + s + "\x1b[0m" })
	if len(lines) != 2 || !strings.Contains(lines[1], "c") {
		t.Fatalf("selected row not kept visible: %#v", lines)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 12 {
			t.Fatalf("line wider than terminal: %q", line)
		}
		if strings.Contains(line, "\x1b[31m") && ansi.StringWidth(ansi.Strip(line)) > 12 {
			t.Fatalf("ANSI cell was not safely truncated: %q", line)
		}
	}
}

func TestTableEmpty(t *testing.T) {
	table := newTable("pods", []Column{{"NAME", 10, 0}})
	if got := ansi.Strip(table.render(30, 3, nil)[1]); got != "no pods" {
		t.Fatalf("empty line: %q", got)
	}
	table.setFilter("api")
	if got := ansi.Strip(table.render(30, 3, nil)[1]); got != "no matches for \"api\"" {
		t.Fatalf("no-match line: %q", got)
	}
}

func tTableTitles(columns []Column) string {
	titles := make([]string, len(columns))
	for i, column := range columns {
		titles[i] = column.Title
	}
	return strings.Join(titles, " ")
}
