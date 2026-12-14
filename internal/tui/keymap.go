package tui

import "fmt"

// KeyScope identifies the component that consumes a key first.
type KeyScope string

const (
	// ScopeGlobal contains commands available from the base dashboard.
	ScopeGlobal KeyScope = "global"
	// ScopeList contains table navigation and filtering keys.
	ScopeList KeyScope = "list"
	// ScopePane contains inspector and output-pane keys.
	ScopePane KeyScope = "pane"
	// ScopeOverlay contains palette, help, form, and confirmation keys.
	ScopeOverlay KeyScope = "overlay"
)

// Binding is one visible keyboard binding. ID is stable for tests and help;
// Key is Bubble Tea's normalized key string.
type Binding struct {
	ID, Key, Label string
	Scope          KeyScope
}

// HelpRow is the small presentation-neutral form consumed by the help overlay.
type HelpRow struct{ Key, Action string }

// KeyMap is the dashboard's sole source of global keyboard bindings.
type KeyMap struct{ bindings []Binding }

// DefaultKeyMap returns the dashboard bindings that are not resource actions.
func DefaultKeyMap() KeyMap {
	return KeyMap{bindings: []Binding{
		{ID: "quit", Key: "q", Label: "quit or close (also :q)", Scope: ScopeGlobal},
		{ID: "interrupt", Key: "ctrl+c", Label: "interrupt job or quit", Scope: ScopeGlobal},
		{ID: "view-vms", Key: "1", Label: "VMs", Scope: ScopeGlobal},
		{ID: "view-networks", Key: "2", Label: "Networks", Scope: ScopeGlobal},
		{ID: "view-engines", Key: "3", Label: "Engines", Scope: ScopeGlobal},
		{ID: "view-events", Key: "4", Label: "Events", Scope: ScopeGlobal},
		{ID: "refresh", Key: "R", Label: "refresh", Scope: ScopeGlobal},
		{ID: "command", Key: ":", Label: "command palette", Scope: ScopeGlobal},
		{ID: "help", Key: "?", Label: "help", Scope: ScopeGlobal},
		{ID: "last-output", Key: "!", Label: "last output", Scope: ScopeGlobal},
		{ID: "filter", Key: "/", Label: "filter", Scope: ScopeList},
		{ID: "move-up", Key: "k", Label: "move up", Scope: ScopeList},
		{ID: "move-down", Key: "j", Label: "move down", Scope: ScopeList},
		{ID: "up", Key: "up", Label: "move up", Scope: ScopeList},
		{ID: "down", Key: "down", Label: "move down", Scope: ScopeList},
		{ID: "top", Key: "g", Label: "first row", Scope: ScopeList},
		{ID: "bottom", Key: "G", Label: "last row", Scope: ScopeList},
		{ID: "page-down", Key: "ctrl+d", Label: "half page down", Scope: ScopeList},
		{ID: "page-up", Key: "ctrl+u", Label: "half page up", Scope: ScopeList},
		{ID: "primary", Key: "enter", Label: "primary action", Scope: ScopeList},
		{ID: "inspector", Key: "i", Label: "inspector", Scope: ScopeList},
		{ID: "actions", Key: "a", Label: "actions", Scope: ScopeList},
		{ID: "close", Key: "esc", Label: "close or clear (also C-[ and ctrl+c)", Scope: ScopeOverlay},
		{ID: "focus-next", Key: "tab", Label: "next pane", Scope: ScopePane},
		{ID: "focus-previous", Key: "shift+tab", Label: "previous pane", Scope: ScopePane},
		{ID: "focus-left", Key: "h", Label: "previous pane", Scope: ScopePane},
		{ID: "focus-right", Key: "l", Label: "next pane", Scope: ScopePane},
	}}
}

// Bindings returns a copy of bindings in scope, preserving display order.
func (m KeyMap) Bindings(scope KeyScope) []Binding {
	var out []Binding
	for _, binding := range m.bindings {
		if binding.Scope == scope {
			out = append(out, binding)
		}
	}
	return out
}

// Lookup returns the binding that consumes key in scope.
func (m KeyMap) Lookup(scope KeyScope, key string) (Binding, bool) {
	for _, binding := range m.bindings {
		if binding.Scope == scope && binding.Key == key {
			return binding, true
		}
	}
	return Binding{}, false
}

// Validate rejects duplicate keys or stable IDs within the same scope.
func (m KeyMap) Validate() error {
	keys := make(map[KeyScope]map[string]bool)
	ids := make(map[KeyScope]map[string]bool)
	for _, binding := range m.bindings {
		if binding.Key == "" || binding.ID == "" || binding.Label == "" {
			return fmt.Errorf("key binding in %q is incomplete", binding.Scope)
		}
		if keys[binding.Scope] == nil {
			keys[binding.Scope], ids[binding.Scope] = make(map[string]bool), make(map[string]bool)
		}
		if keys[binding.Scope][binding.Key] {
			return fmt.Errorf("duplicate key %q in %q", binding.Key, binding.Scope)
		}
		if ids[binding.Scope][binding.ID] {
			return fmt.Errorf("duplicate binding %q in %q", binding.ID, binding.Scope)
		}
		keys[binding.Scope][binding.Key], ids[binding.Scope][binding.ID] = true, true
	}
	return nil
}

// HelpRows derives help text from bindings plus actions currently available to
// a resource. Disabled actions remain visible with their reason.
func (m KeyMap) HelpRows(scopes []KeyScope, actions []Action, row Row) []HelpRow {
	seen := make(map[string]bool)
	var out []HelpRow
	for _, scope := range scopes {
		for _, binding := range m.Bindings(scope) {
			if !seen[binding.Key] {
				out, seen[binding.Key] = append(out, HelpRow{Key: binding.Key, Action: binding.Label}), true
			}
		}
	}
	for _, action := range actions {
		if action.Key == "" || seen[action.Key] {
			continue
		}
		label := action.Label
		if available := action.Available(row); !available.Enabled && available.Reason != "" {
			label += " — " + available.Reason
		}
		out, seen[action.Key] = append(out, HelpRow{Key: action.Key, Action: label}), true
	}
	return out
}
