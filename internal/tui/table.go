package tui

import (
	"fmt"
	"strings"
	"time"
)

// tableModel is a filtered, selectable table. It deliberately contains no
// Bubble Tea state so a root model can compose it in any pane.
type tableModel struct {
	thing    string
	columns  []Column
	rows     []Row
	filter   string
	selected int
	offset   int
	loaded   bool
	err      error
	staleAt  time.Time
}

// table remains the compatibility name used by the pre-pane root model.
type table = tableModel

func newTable(thing string, columns []Column) *tableModel {
	return &tableModel{thing: thing, columns: append([]Column(nil), columns...)}
}

func (t *tableModel) filteredRows() []Row {
	if t.filter == "" {
		return t.rows
	}
	needle := strings.ToLower(t.filter)
	filtered := make([]Row, 0, len(t.rows))
	for _, row := range t.rows {
		matched := false
		for _, cell := range row.Cells {
			if strings.Contains(strings.ToLower(cell), needle) {
				matched = true
				break
			}
		}
		if matched {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func (t *tableModel) setRows(rows []Row) {
	var selectedID string
	selected := false
	if current, ok := t.selectedRow(); ok {
		selectedID = current.ID
		selected = true
	}
	t.rows = append([]Row(nil), rows...)
	t.loaded, t.err, t.staleAt = true, nil, time.Time{}
	filtered := t.filteredRows()
	if selected {
		for i, row := range filtered {
			if row.ID == selectedID {
				t.selected = i
				t.clamp()
				return
			}
		}
	}
	t.clamp()
}

func (t *tableModel) setFilter(filter string) {
	t.filter = filter
	t.clamp()
}

func (t *tableModel) move(n int) {
	t.selected += n
	t.clamp()
}

func (t *tableModel) top() {
	t.selected = 0
	t.clamp()
}

func (t *tableModel) bottom() {
	t.selected = len(t.filteredRows()) - 1
	t.clamp()
}

func (t *tableModel) page(height int) {
	t.move(max(1, height))
}

func (t *tableModel) selectedRow() (Row, bool) {
	rows := t.filteredRows()
	if t.selected < 0 || t.selected >= len(rows) {
		return Row{}, false
	}
	return rows[t.selected], true
}

func (t *tableModel) clamp() {
	rows := t.filteredRows()
	if len(rows) == 0 {
		t.selected = 0
		t.offset = 0
		return
	}
	t.selected = min(max(0, t.selected), len(rows)-1)
	t.offset = min(max(0, t.offset), len(rows)-1)
}

func (t *tableModel) visibleColumns(width int) []Column {
	columns := append([]Column(nil), t.columns...)
	for totalWidth(columns) > width {
		index := -1
		for i, column := range columns {
			if column.Priority == 0 || (index >= 0 && column.Priority <= columns[index].Priority) {
				continue
			}
			index = i
		}
		if index < 0 {
			break
		}
		columns = append(columns[:index], columns[index+1:]...)
	}
	if len(columns) == 0 {
		return columns
	}
	if totalWidth(columns) < width {
		columns[len(columns)-1].Width += width - totalWidth(columns)
	}
	if totalWidth(columns) > width {
		remaining := max(0, width-len(columns)+1)
		for i := range columns {
			columns[i].Width = min(columns[i].Width, remaining)
			remaining -= columns[i].Width
			if i < len(columns)-1 {
				remaining--
			}
		}
	}
	return columns
}

// setLoadError keeps existing rows visible as stale data. Before a successful
// load it instead selects the first-load error state.
func (t *tableModel) setLoadError(err error, at time.Time) {
	t.err = err
	if t.loaded && !at.IsZero() {
		t.staleAt = at
	}
}

func (t *tableModel) clearError() { t.err, t.staleAt = nil, time.Time{} }

func totalWidth(columns []Column) int {
	width := max(0, len(columns)-1)
	for _, column := range columns {
		width += max(0, column.Width)
	}
	return width
}

// render returns the header followed by the rows that fit below it.
func (t *tableModel) render(width, height int, stateStyle func(string) string) []string {
	columns := t.visibleColumns(width)
	layout := make([]tableColumn, len(columns))
	for i, column := range columns {
		layout[i] = tableColumn{width: column.Width}
	}
	headerValues := make([]string, len(columns))
	for i, column := range columns {
		headerValues[i] = column.Title
	}
	header := truncate((Model{}).bold(renderColumns(layout, headerValues...)), width)
	lines := []string{header}
	rows := t.filteredRows()
	if len(rows) == 0 {
		message := "no " + t.thing
		if t.filter != "" {
			message = `no matches for "` + t.filter + `"`
		}
		return append(lines, truncate((Model{}).dim(message), width))
	}
	visible := max(0, height-1)
	if visible == 0 {
		return lines
	}
	if t.selected < t.offset {
		t.offset = t.selected
	}
	if t.selected >= t.offset+visible {
		t.offset = t.selected - visible + 1
	}
	t.offset = min(max(0, t.offset), max(0, len(rows)-visible))
	for i, row := range rows[t.offset:min(len(rows), t.offset+visible)] {
		values := make([]string, len(columns))
		for i, column := range columns {
			if i < len(row.Cells) {
				values[i] = row.Cells[i]
			}
			if strings.EqualFold(column.Title, "STATE") && stateStyle != nil {
				values[i] = stateStyle(values[i])
			}
		}
		line := renderColumns(layout, values...)
		if t.offset+i == t.selected {
			line = (Model{}).selectedStyle(line)
		}
		lines = append(lines, truncate(line, width))
	}
	return lines
}

// renderWithTheme renders a rectangle-sized table using cached capabilities.
// The title records focus in text, rather than relying on a coloured border.
func (t *tableModel) renderWithTheme(area rect, theme Theme, title string, focused bool, now time.Time, empty EmptyState) []string {
	if area.empty() {
		return nil
	}
	lines := make([]string, 0, area.Height)
	if title != "" {
		focus := ""
		if focused {
			focus = " [focus]"
		}
		lines = append(lines, truncate(theme.Bold(title)+theme.Accent(focus), area.Width))
	}
	if t.err != nil && !t.loaded {
		return padRect(lines, area.Width, area.Height, theme.Error("Unable to load: "+t.err.Error()), "R retry · :system doctor")
	}
	if t.err != nil && t.loaded {
		age := ""
		if !t.staleAt.IsZero() && !now.IsZero() {
			age = " · " + formatAge(now.Sub(t.staleAt))
		}
		lines = append(lines, truncate(theme.Pending("STALE"+age+" · "+t.err.Error()+" · R retry"), area.Width))
	}
	rows := t.filteredRows()
	if len(rows) == 0 {
		message := "No " + t.thing + " yet"
		if t.filter != "" {
			message = `No matches for "` + t.filter + `"`
		} else if empty.Title != "" {
			message = empty.Title
		}
		lines = append(lines, truncate(message, area.Width))
		if t.filter == "" && empty.Detail != "" {
			lines = append(lines, truncate(empty.Detail, area.Width))
		}
		if t.filter == "" && empty.NextAction != "" {
			lines = append(lines, truncate(empty.NextAction, area.Width))
		}
		return padRect(lines, area.Width, area.Height)
	}

	available := area.Height - len(lines)
	if available <= 0 {
		return padRect(lines, area.Width, area.Height)
	}
	columns := t.visibleColumns(area.Width)
	layout := make([]tableColumn, len(columns))
	headers := make([]string, len(columns))
	for i, column := range columns {
		layout[i], headers[i] = tableColumn{width: column.Width}, column.Title
	}
	lines = append(lines, truncate(theme.Bold(renderColumns(layout, headers...)), area.Width))
	available--
	if available <= 0 {
		return padRect(lines, area.Width, area.Height)
	}
	if t.selected < t.offset {
		t.offset = t.selected
	}
	if t.selected >= t.offset+available {
		t.offset = t.selected - available + 1
	}
	t.offset = min(max(0, t.offset), max(0, len(rows)-available))
	for i, row := range rows[t.offset:min(len(rows), t.offset+available)] {
		values := make([]string, len(columns))
		for j, column := range columns {
			if j < len(row.Cells) {
				values[j] = row.Cells[j]
			}
			switch {
			case strings.EqualFold(column.Title, "STATE"):
				values[j] = theme.State(values[j])
			case row.Muted && t.offset+i != t.selected:
				values[j] = theme.Dim(values[j])
			}
		}
		line := renderColumns(layout, values...)
		if t.offset+i == t.selected {
			line = theme.Selected(line)
		}
		lines = append(lines, truncate(line, area.Width))
	}
	return padRect(lines, area.Width, area.Height)
}

func padRect(lines []string, width, height int, extra ...string) []string {
	for _, line := range extra {
		if len(lines) >= height {
			break
		}
		lines = append(lines, truncate(line, width))
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func formatAge(age time.Duration) string {
	if age < time.Second {
		return "just now"
	}
	if age < time.Minute {
		return fmt.Sprintf("%ds ago", int(age.Seconds()))
	}
	return fmt.Sprintf("%dm ago", int(age.Minutes()))
}
