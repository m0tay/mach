package tui

import "testing"

func TestDefaultKeyMapIsUniqueAndGeneratesHelp(t *testing.T) {
	keys := DefaultKeyMap()
	if err := keys.Validate(); err != nil {
		t.Fatal(err)
	}
	rows := keys.HelpRows([]KeyScope{ScopeGlobal, ScopeList}, []Action{
		{Key: "D", Label: "delete", Availability: func(Row) Availability { return Availability{Reason: "system VM"} }},
	}, Row{ID: "mach-system"})
	if len(rows) == 0 || rows[0].Key != "q" {
		t.Fatalf("help rows = %#v", rows)
	}
	found := false
	for _, row := range rows {
		if row.Key == "D" && row.Action == "delete — system VM" {
			found = true
		}
	}
	if !found {
		t.Fatalf("action help missing: %#v", rows)
	}
}

func TestKeyMapRejectsDuplicateScopeKey(t *testing.T) {
	keys := KeyMap{bindings: []Binding{
		{ID: "one", Key: "x", Label: "one", Scope: ScopeList},
		{ID: "two", Key: "x", Label: "two", Scope: ScopeList},
	}}
	if err := keys.Validate(); err == nil {
		t.Fatal("expected duplicate binding error")
	}
}
