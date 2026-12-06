package tui

import (
	"strings"
)

type table struct {
	thing    string
	columns  []Column
	rows     []Row
	filter   string
	selected int
	offset   int
}

func newTable(thing string, columns []Column) *table {
	return &table{thing: thing, columns: append([]Column(nil), columns...)}
}

func (t *table) filteredRows() []Row {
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

func (t *table) setRows(rows []Row) {
	var selectedID string
	selected := false
	if current, ok := t.selectedRow(); ok {
		selectedID = current.ID
		selected = true
	}
	t.rows = append([]Row(nil), rows...)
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

func (t *table) setFilter(filter string) {
	t.filter = filter
	t.clamp()
}

func (t *table) move(n int) {
	t.selected += n
	t.clamp()
}

func (t *table) top() {
	t.selected = 0
	t.clamp()
}

func (t *table) bottom() {
	t.selected = len(t.filteredRows()) - 1
	t.clamp()
}

func (t *table) page(height int) {
	t.move(max(1, height))
}

func (t *table) selectedRow() (Row, bool) {
	rows := t.filteredRows()
	if t.selected < 0 || t.selected >= len(rows) {
		return Row{}, false
	}
	return rows[t.selected], true
}

func (t *table) clamp() {
	rows := t.filteredRows()
	if len(rows) == 0 {
		t.selected = 0
		t.offset = 0
		return
	}
	t.selected = min(max(0, t.selected), len(rows)-1)
	t.offset = min(max(0, t.offset), len(rows)-1)
}

func (t *table) visibleColumns(width int) []Column {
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

func totalWidth(columns []Column) int {
	width := max(0, len(columns)-1)
	for _, column := range columns {
		width += max(0, column.Width)
	}
	return width
}

// render returns the header followed by the rows that fit below it.
func (t *table) render(width, height int, stateStyle func(string) string) []string {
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
