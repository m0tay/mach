package tui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const refreshEvery = 2 * time.Second

type mode uint8

const (
	modeList mode = iota
	modeFilter
	modeConfirmDelete
	modeLogs
	modeCommand
)

type loadedMsg struct {
	vms     []VM
	engines []Engine
	err     error
}
type resourceMsg struct {
	index int
	rows  []Row
	err   error
}
type actionMsg struct {
	verb, label, name, text string
	err                     error
}
type clearStatusMsg struct{}
type viewState struct {
	resource Resource
	table    *table
	err      error
}

type Model struct {
	ctx                       context.Context
	b                         Backend
	version                   string
	resources                 []Resource
	views                     []viewState
	current                   int
	vms                       []VM
	engines                   []Engine
	selected                  int
	showSystem                bool
	filter                    string
	filterInput               string
	filterSaved               string
	mode                      mode
	help                      bool
	width, height             int
	status                    string
	statusError               bool
	busy                      map[string]string
	confirm                   Action
	confirmRow                Row
	logsName, logs, paneTitle string
	logOffset                 int
	command                   string
	commandHistory            history
	completer                 completer
}

func NewModel(ctx context.Context, b Backend, version string) Model {
	if ctx == nil {
		ctx = context.Background()
	}
	r := newVMResource(b)
	return Model{ctx: ctx, b: b, version: version, width: 80, height: 24, busy: make(map[string]string), resources: []Resource{r}, views: []viewState{{resource: r, table: newTable("vm", r.Columns())}}}
}
func Run(ctx context.Context, b Backend, version string, opts Options) error {
	m := NewModel(ctx, b, version)
	for _, r := range opts.Resources {
		m.resources = append(m.resources, r)
		m.views = append(m.views, viewState{resource: r, table: newTable(r.Name(), r.Columns())})
	}
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	return err
}
func (m Model) Init() tea.Cmd { return tea.Batch(m.load(), tick()) }
func tick() tea.Cmd           { return tea.Tick(refreshEvery, func(time.Time) tea.Msg { return time.Now() }) }
func clearStatus() tea.Cmd {
	return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return clearStatusMsg{} })
}
func (m Model) load() tea.Cmd {
	i := m.current
	r := m.resources[i]
	return func() tea.Msg { rows, err := r.List(m.ctx); return resourceMsg{i, rows, err} }
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(0, x.Width), max(0, x.Height)
	case time.Time:
		return m, tea.Batch(m.load(), tick())
	case loadedMsg:
		m.vms, m.engines = x.vms, x.engines
		if x.err != nil {
			m.setStatus(x.err.Error(), true)
			return m, clearStatus()
		}
		rows := make([]Row, 0, len(x.vms))
		if r, ok := m.resources[0].(*vmResource); ok {
			for _, v := range x.vms {
				r.system[v.Name] = v.System
			}
		}
		for _, v := range x.vms {
			if !v.System || m.showSystem {
				rows = append(rows, Row{ID: v.Name, State: v.State, Cells: []string{v.Name, v.State, v.Distro, fmt.Sprint(v.CPUs), fmt.Sprintf("%d MiB", v.MemoryMiB), v.IP}})
			}
		}
		m.views[0].table.setRows(rows)
		m.views[0].err = nil
		m.syncVM()
	case resourceMsg:
		if x.index < len(m.views) {
			v := &m.views[x.index]
			if x.err != nil {
				v.err = x.err
			} else {
				v.err = nil
				v.table.setRows(x.rows)
			}
			if x.index == 0 {
				m.syncVM()
			}
		}
	case actionMsg:
		if x.label == "" {
			x.label = x.verb
		}
		if x.err != nil {
			m.setStatus(x.err.Error(), true)
		} else {
			if x.text != "" {
				title := m.resources[m.current].Name() + ": " + x.label + " " + x.name
				if m.current == 0 && x.label == "logs" {
					title = "logs: " + x.name
				}
				m.mode, m.logs, m.logsName, m.paneTitle, m.logOffset = modeLogs, x.text, x.name, title, 0
			}
			m.setStatus(x.label+" "+x.name, false)
		}
		return m, tea.Batch(m.load(), clearStatus())
	case clearStatusMsg:
		m.clearStatus()
	case tea.KeyMsg:
		m.clearStatus()
		return m.handleKey(x.Key())
	}
	return m, nil
}

func (m Model) handleKey(k tea.Key) (tea.Model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.help {
		if key == "?" || key == "esc" || key == "q" {
			m.help = false
		}
		return m, nil
	}
	if m.mode == modeLogs {
		lines := strings.Count(m.logs, "\n") + 1
		switch key {
		case "q", "esc":
			m.mode = modeList
		case "j", "down":
			m.logOffset = min(lines-1, m.logOffset+1)
		case "k", "up":
			m.logOffset = max(0, m.logOffset-1)
		case "g":
			m.logOffset = 0
		case "G":
			m.logOffset = max(0, lines-max(1, m.height-3))
		}
		return m, nil
	}
	if m.mode == modeFilter {
		switch key {
		case "enter":
			m.setFilter(m.filterInput)
			m.mode = modeList
		case "esc":
			m.filterInput = m.filterSaved
			m.setFilter(m.filterSaved)
			m.mode = modeList
		case "backspace":
			if n := len(m.filterInput); n > 0 {
				m.filterInput = m.filterInput[:n-1]
			}
			m.setFilter(m.filterInput)
		default:
			if k.Text != "" {
				m.filterInput += k.Text
				m.setFilter(m.filterInput)
			}
		}
		return m, nil
	}
	if m.mode == modeConfirmDelete {
		m.mode = modeList
		if key == "y" {
			return m.runAction(m.confirm, m.confirmRow)
		}
		return m, nil
	}
	if m.mode == modeCommand {
		return m.commandKey(k)
	}
	if key == "q" {
		return m, tea.Quit
	}
	if key == "?" {
		m.help = true
		return m, nil
	}
	switch key {
	case "j", "down":
		m.activeTable().move(1)
	case "k", "up":
		m.activeTable().move(-1)
	case "g":
		m.activeTable().top()
	case "G":
		m.activeTable().bottom()
	case "ctrl+d":
		m.activeTable().page(max(1, m.height/2))
	case "ctrl+u":
		m.activeTable().page(-max(1, m.height/2))
	case "/":
		m.mode, m.filterInput, m.filterSaved = modeFilter, m.activeTable().filter, m.activeTable().filter
	case "esc":
		if m.activeTable().filter != "" {
			m.setFilter("")
		}
	case "R":
		return m, m.load()
	case "S":
		if r, ok := m.resources[0].(*vmResource); ok {
			r.showSystem = !r.showSystem
			m.showSystem = r.showSystem
			if len(m.vms) > 0 {
				rows := make([]Row, 0, len(m.vms))
				for _, v := range m.vms {
					if !v.System || m.showSystem {
						rows = append(rows, Row{ID: v.Name, State: v.State, Cells: []string{v.Name, v.State, v.Distro, fmt.Sprint(v.CPUs), fmt.Sprintf("%d MiB", v.MemoryMiB), v.IP}})
					}
				}
				m.views[0].table.setRows(rows)
			}
			return m, m.load()
		}
	case ":":
		m.mode = modeCommand
		m.command = ""
		m.completer.reset()
	default:
		return m.actionKey(key)
	}
	m.syncVM()
	return m, nil
}

func (m Model) commandKey(k tea.Key) (tea.Model, tea.Cmd) {
	key := k.String()
	views := m.viewNames()
	switch key {
	case "esc":
		m.mode = modeList
	case "enter":
		m.commandHistory.add(m.command)
		result, err := resolve(m.command, views)
		if err != nil {
			m.setStatus(err.Error(), true)
			m.mode = modeList
			return m, clearStatus()
		}
		if result.Builtin == BuiltinQuit {
			return m, tea.Quit
		}
		if result.Builtin == BuiltinHelp {
			m.help = true
			m.mode = modeList
			return m, nil
		}
		for i, v := range m.resources {
			if v.Name() == result.Canonical {
				m.current = i
				m.setFilter(result.Filter)
				m.mode = modeList
				return m, m.load()
			}
		}
	case "tab", "shift+tab":
		m.command, _ = m.completer.complete(m.command, views, key == "shift+tab")
	case "up":
		m.command = m.commandHistory.up(m.command)
	case "down":
		m.command = m.commandHistory.down()
	case "backspace":
		if n := len(m.command); n > 0 {
			m.command = m.command[:n-1]
		}
		m.completer.reset()
	default:
		if k.Text != "" {
			m.command += k.Text
			m.completer.reset()
		}
	}
	return m, nil
}
func (m Model) actionKey(key string) (tea.Model, tea.Cmd) {
	if key == "d" {
		if row, ok := m.activeTable().selectedRow(); ok {
			return m.describe(row)
		}
		return m, nil
	}
	for _, a := range m.resources[m.current].Actions() {
		if a.Key != key {
			continue
		}
		row, ok := m.activeTable().selectedRow()
		if !ok {
			return m, nil
		}
		if key == "D" && m.current == 0 {
			if r, ok := m.resources[0].(*vmResource); ok && r.isSystem(row.ID) {
				m.setStatus("system VMs cannot be deleted", true)
				return m, nil
			}
		}
		if a.Confirm {
			m.mode = modeConfirmDelete
			m.confirm, m.confirmRow = a, row
			return m, nil
		}
		return m.runAction(a, row)
	}
	return m, nil
}
func (m Model) runAction(a Action, row Row) (tea.Model, tea.Cmd) {
	if a.Interactive != nil {
		if cmd := a.Interactive(row); cmd != nil {
			return m, tea.ExecProcess(cmd, func(err error) tea.Msg { return actionMsg{label: a.Label, name: row.ID, err: err} })
		}
	}
	return m, func() tea.Msg {
		text, err := a.Run(m.ctx, row)
		return actionMsg{label: a.Label, name: row.ID, text: text, err: err}
	}
}
func (m Model) describe(row Row) (tea.Model, tea.Cmd) {
	return m, func() tea.Msg {
		text, err := m.resources[m.current].Describe(m.ctx, row)
		return actionMsg{label: "describe", name: row.ID, text: text, err: err}
	}
}
func (m *Model) activeTable() *table { return m.views[m.current].table }
func (m *Model) setFilter(s string) {
	m.activeTable().setFilter(s)
	m.filter = s
	m.selected = m.activeTable().selected
}
func (m *Model) syncVM() {
	if len(m.views) == 0 {
		return
	}
	m.selected = m.views[0].table.selected
	if m.current < len(m.views) {
		m.filter = m.views[m.current].table.filter
	}
}

// viewDescriptions labels the ":" completion popup.
var viewDescriptions = map[string]string{
	"vm": "Linux VMs", "containers": "Docker containers", "images": "Docker images",
	"pods": "K3s pods", "deployments": "K3s deployments", "services": "K3s services",
	"nodes": "K3s nodes", "network": "NAT addresses and published ports",
	"dns": "DNS listener and resolver", "config": "controller settings",
	"system": "controller and engine status",
}

func (m Model) viewNames() []ViewName {
	out := make([]ViewName, len(m.resources))
	for i, r := range m.resources {
		desc := viewDescriptions[r.Name()]
		if desc == "" {
			desc = r.Name()
		}
		out[i] = ViewName{Name: r.Name(), Aliases: r.Aliases(), Desc: desc}
	}
	return out
}
func (m Model) selectedVMName() string {
	if m.current != 0 {
		return ""
	}
	if r, ok := m.activeTable().selectedRow(); ok {
		return r.ID
	}
	return ""
}
func (m Model) selectedVM() (VM, bool) {
	if m.current != 0 {
		return VM{}, false
	}
	row, ok := m.activeTable().selectedRow()
	if !ok {
		return VM{}, false
	}
	return VM{Name: row.ID, State: row.State}, true
}
func (m Model) visible() []VM {
	if m.current != 0 {
		return nil
	}
	rows := m.activeTable().filteredRows()
	out := make([]VM, 0, len(rows))
	for _, r := range rows {
		if m.filter != "" && !strings.Contains(strings.ToLower(r.ID), strings.ToLower(m.filter)) {
			continue
		}
		out = append(out, VM{Name: r.ID, State: r.State})
	}
	return out
}
func (m *Model) setStatus(s string, bad bool) { m.status, m.statusError = s, bad }
func (m *Model) clearStatus()                 { m.status = ""; m.statusError = false }

func (m Model) View() tea.View { v := tea.NewView(m.view()); v.AltScreen = true; return v }
func (m Model) view() string {
	w, h := max(1, m.width), max(1, m.height)
	if m.help {
		return m.helpView(w, h)
	}
	if m.mode == modeLogs {
		return m.logsView(w, h)
	}
	v := m.views[m.current]
	rows := len(v.table.filteredRows())
	header := m.bold("mach " + m.version + " · " + v.resource.Name() + fmt.Sprintf(" (%d)", rows))
	if m.current == 0 {
		sum := ""
		for _, e := range m.engines {
			sum += e.Name + " " + m.stateStyle(e.State) + " · "
		}
		if sum != "" {
			header += strings.Repeat(" ", max(1, w-lipgloss.Width(header)-lipgloss.Width(sum))) + sum
		}
	}
	lines := []string{header}
	if v.err != nil {
		lines = append(lines, m.red(v.err.Error()))
	} else {
		lines = append(lines, v.table.render(w, max(1, h-4), m.stateStyle)...)
	}
	if m.mode == modeFilter {
		lines = append(lines, "filter: "+m.filterInput+" (enter applies, esc cancels)")
	} else if m.mode == modeConfirmDelete {
		lines = append(lines, m.confirm.Label+" "+m.confirmRow.Cells[0]+"? y to confirm")
	} else if m.filter != "" {
		lines = append(lines, "filter: "+m.filter+" (esc clears)")
	}
	if m.mode == modeCommand {
		cs := candidates(m.command, m.viewNames())
		for _, c := range cs[:min(8, len(cs))] {
			lines = append(lines, m.dim(c.Text+"  "+c.Desc))
		}
		lines = append(lines, ": "+m.command)
	}
	for len(lines) < max(1, h-2) {
		lines = append(lines, "")
	}
	lines = append(lines, m.hints())
	if m.status != "" {
		if m.statusError {
			lines = append(lines, m.red(m.status))
		} else {
			lines = append(lines, m.dim(m.status))
		}
	}
	return strings.Join(fitLines(lines[:min(len(lines), h)], w), "\n")
}
func (m Model) hints() string {
	parts := []string{m.cyan("j/k") + " move"}
	shown := map[string]bool{}
	for _, a := range m.resources[m.current].Actions() {
		if shown[a.Label] { // one hint per action; alternate keys stay bound
			continue
		}
		shown[a.Label] = true
		parts = append(parts, m.cyan(a.Key)+" "+a.Label)
	}
	parts = append(parts, m.cyan("d")+" describe", m.cyan(":")+" view", m.cyan("?")+" help")
	s := strings.Join(parts, "  ")
	if lipgloss.Width(s) <= m.width {
		return s
	}
	return m.cyan("j/k") + " move  " + m.cyan(":") + " view  " + m.cyan("?") + " help"
}
func (m Model) logsView(w, h int) string {
	lines := strings.Split(m.logs, "\n")
	start := min(max(0, m.logOffset), max(0, len(lines)-1))
	end := min(len(lines), start+max(1, h-2))
	out := []string{m.bold(m.paneTitle)}
	out = append(out, lines[start:end]...)
	for len(out) < max(1, h-1) {
		out = append(out, "")
	}
	out = append(out, m.cyan("j/k")+" scroll  "+m.cyan("q")+" back")
	return strings.Join(fitLines(out[:min(len(out), h)], w), "\n")
}
func (m Model) helpView(w, h int) string {
	s := []string{m.bold("Mach dashboard help"), "", m.cyan("j/k arrows g/G ctrl-d/u") + " navigate", m.cyan("/") + " filter; " + m.cyan(":") + " switch views and complete", m.cyan("s x r D") + " VM actions (y confirms delete)", m.cyan("d") + " describe; " + m.cyan("enter o l") + " shell/logs", m.cyan("S R ? q") + " system VMs, refresh, help, quit"}
	for len(s) < h {
		s = append(s, "")
	}
	return strings.Join(fitLines(s[:min(len(s), h)], w), "\n")
}
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}
func fitLines(lines []string, w int) []string {
	for i := range lines {
		lines[i] = truncate(lines[i], w)
	}
	return lines
}
func noColor() bool { return os.Getenv("NO_COLOR") != "" }
func (m Model) style(s string, f func(lipgloss.Style) lipgloss.Style) string {
	if noColor() {
		return s
	}
	return f(lipgloss.NewStyle()).Render(s)
}
func (m Model) bold(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Bold(true) })
}
func (m Model) dim(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Faint(true) })
}
func (m Model) cyan(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("6")) })
}
func (m Model) red(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("1")) })
}
func (m Model) green(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("2")) })
}
func (m Model) yellow(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("3")) })
}
func (m Model) stateStyle(s string) string {
	switch strings.ToLower(s) {
	case "running", "reachable":
		return m.green(s)
	case "starting", "stopping", "restarting":
		return m.yellow(s)
	case "error", "failed":
		return m.red(s)
	case "stopped":
		return m.dim(s)
	}
	return s
}

type tableColumn struct{ width int }

func renderColumns(columns []tableColumn, values ...string) string {
	var b strings.Builder
	for i, column := range columns {
		if i > 0 {
			b.WriteByte(' ')
		}
		if i < len(values) {
			b.WriteString(pad(truncate(values[i], column.width), column.width))
		}
	}
	return b.String()
}
func pad(s string, width int) string { return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s))) }
func (m Model) selectedStyle(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Reverse(true) })
}
