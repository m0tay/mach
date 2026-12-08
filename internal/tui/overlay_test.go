package tui

import (
	"strings"
	"testing"
)

func TestActionPaletteKeepsDisabledActionsDiscoverable(t *testing.T) {
	row := Row{ID: "system"}
	p := newActionPalette([]Action{
		{ID: "start", Key: "s", Label: "start"},
		{ID: "delete", Key: "D", Label: "delete", Availability: func(Row) Availability { return Availability{Reason: "system VM"} }},
	}, row)
	if got := p.view(39, 9, NewTheme(Capabilities{})); !strings.Contains(got, "system VM") {
		t.Fatalf("disabled reason missing: %q", got)
	}
	p.setQuery("delete")
	action, available, ok := p.selectedAction()
	if !ok || action.ID != "delete" || available.Enabled || available.Reason != "system VM" {
		t.Fatalf("selected = %#v, %#v, %v", action, available, ok)
	}
}

func TestOverlayStackUsesTopAndSmallLayoutIsSafe(t *testing.T) {
	var stack overlayStack
	stack.push(newActionPalette(nil, Row{}))
	stack.push(newHelp(DefaultKeyMap(), []KeyScope{ScopeGlobal}, nil, Row{}))
	if stack.len() != 2 || stack.top().kind() != overlayHelp {
		t.Fatalf("stack = %#v", stack)
	}
	if got := stack.view(39, 9, NewTheme(Capabilities{})); got == "" || !strings.Contains(got, "Help") {
		t.Fatalf("small overlay = %q", got)
	}
	stack.pop()
	if stack.top().kind() != overlayPalette {
		t.Fatal("pop did not reveal palette")
	}
}

func TestEveryOverlayRendersAtSurvivalSize(t *testing.T) {
	theme := NewTheme(Capabilities{})
	overlays := []overlay{
		newActionPalette([]Action{{Key: "x", Label: "stop"}}, Row{}),
		newHelp(DefaultKeyMap(), []KeyScope{ScopeGlobal}, nil, Row{}),
		newForm([]Field{{Name: "name", Label: "Name", Required: true}}),
		newConfirmation(Action{Label: "delete", Danger: DangerTypedTarget}, Row{ID: "alpha"}),
	}
	for _, item := range overlays {
		if got := item.view(39, 9, theme); got == "" {
			t.Fatalf("%T did not render", item)
		}
	}
}
