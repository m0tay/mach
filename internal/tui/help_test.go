package tui

import (
	"strings"
	"testing"
)

func TestHelpIsDerivedFromKeymapAndActions(t *testing.T) {
	keys := DefaultKeyMap()
	help := newHelp(keys, []KeyScope{ScopeGlobal, ScopeList}, []Action{{Key: "D", Label: "delete", Availability: func(Row) Availability {
		return Availability{Reason: "system VM"}
	}}}, Row{ID: "mach-system"})
	got := help.view(80, 40, NewTheme(Capabilities{}))
	for _, want := range []string{"q  quit", "D  delete — system VM", "Focus is explicit"} {
		if !strings.Contains(got, want) {
			t.Fatalf("help missing %q: %s", want, got)
		}
	}
}
