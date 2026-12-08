package tui

// helpModel is generated entirely from the central key map and current
// resource actions. It has no hand-maintained list of dashboard keys.
type helpModel struct {
	rows   []HelpRow
	offset int
}

func newHelp(keys KeyMap, scopes []KeyScope, actions []Action, row Row) *helpModel {
	return &helpModel{rows: keys.HelpRows(scopes, actions, row)}
}

func (*helpModel) kind() overlayKind { return overlayHelp }

func (h *helpModel) move(delta, height int) {
	maxOffset := max(0, len(h.rows)-max(1, height-3))
	h.offset = min(max(0, h.offset+delta), maxOffset)
}

func (h *helpModel) view(width, height int, theme Theme) string {
	lines := []string{theme.Bold("Help"), "Focus is explicit: tab or h/l moves between visible panes."}
	room := max(1, height-3)
	start := min(h.offset, len(h.rows))
	end := min(len(h.rows), start+room)
	for _, row := range h.rows[start:end] {
		lines = append(lines, row.Key+"  "+row.Action)
	}
	lines = append(lines, ":help opens command help  esc close")
	return overlayLines(lines, width, height)
}
