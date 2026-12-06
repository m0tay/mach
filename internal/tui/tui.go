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
type shellMsg struct{ err error }
type completionCacheEntry struct {
	at    time.Time
	items []Completion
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
	shell                     Shell
	completionCache           map[string]completionCacheEntry
}

func NewModel(ctx context.Context, b Backend, version string) Model {
	if ctx == nil {
		ctx = context.Background()
	}
	r := newVMResource(b)
	return Model{ctx: ctx, b: b, version: version, width: 80, height: 24, busy: make(map[string]string), completionCache: make(map[string]completionCacheEntry), resources: []Resource{r}, views: []viewState{{resource: r, table: newTable("vm", r.Columns())}}}
}
func Run(ctx context.Context, b Backend, version string, opts Options) error {
	m := NewModel(ctx, b, version)
	m.shell = opts.Shell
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
	case shellMsg:
		if x.err != nil {
			m.setStatus(x.err.Error(), true)
		} else {
			m.setStatus("done", false)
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
	switch key {
	case "esc":
		m.mode = modeList
	case "enter":
		m.commandHistory.add(m.command)
		args, err := splitWords(m.command)
		if err != nil {
			m.setStatus(err.Error(), true)
			return m, clearStatus()
		}
		if len(args) == 0 {
			m.mode = modeList
			return m, nil
		}
		if args[0] == "q" || args[0] == "quit" {
			return m, tea.Quit
		}
		if m.shellLine(args) {
			m.mode = modeList
			m.setStatus("running: machctl "+strings.Join(args, " "), false)
			if m.shell.Command == nil {
				m.setStatus("command execution unavailable", true)
				return m, clearStatus()
			}
			return m, tea.ExecProcess(m.shell.Command(args), func(err error) tea.Msg { return shellMsg{err: err} })
		}
		result, err := resolve(strings.Join(args, " "), m.viewNames())
		if err != nil {
			m.setStatus(err.Error(), true)
			m.mode = modeList
			return m, clearStatus()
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
		m.command, _ = m.completePrompt(m.command, key == "shift+tab")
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

func (m Model) shellLine(words []string) bool {
	if len(words) == 0 {
		return false
	}
	if len(words) == 1 && viewWord(m.viewNames(), words[0]) {
		return false
	}
	if strings.HasPrefix(words[0], "-") {
		return true
	}
	for _, group := range m.shell.Groups {
		if strings.EqualFold(group, words[0]) {
			return true
		}
	}
	return false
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
	bottom := m.bottomLines()
	lines := []string{header}
	if v.err != nil {
		lines = append(lines, m.red(v.err.Error()))
	} else {
		lines = append(lines, v.table.render(w, max(1, h-1-len(bottom)), m.stateStyle)...)
	}
	for len(lines) < max(1, h-len(bottom)) {
		lines = append(lines, "")
	}
	lines = append(lines, bottom...)
	return strings.Join(fitLines(lines[:min(len(lines), h)], w), "\n")
}
func (m Model) bottomLines() []string {
	if m.mode == modeFilter {
		return []string{"filter: " + m.filterInput + " (enter applies, esc cancels)"}
	}
	if m.mode == modeConfirmDelete {
		return []string{m.confirm.Label + " " + m.confirmRow.Cells[0] + "? y to confirm"}
	}
	if m.mode == modeCommand {
		return m.commandLines()
	}
	if m.status != "" {
		if m.statusError {
			return []string{m.red(m.status)}
		}
		return []string{m.dim(m.status)}
	}
	if m.filter != "" {
		return []string{"filter: " + m.filter + " (esc clears)"}
	}
	return []string{m.hints()}
}

func (m Model) popupCandidates() []Completion {
	items := m.cachedCompletions(m.command)
	if len(items) == 0 {
		return nil
	}
	return items
}

func (m Model) cachedCompletions(input string) []Completion {
	if e, ok := m.completionCache[input]; ok && time.Since(e.at) < 3*time.Second {
		return e.items
	}
	words, err := promptWords(input)
	if err != nil {
		return nil
	}
	var items []Completion
	first := len(words) <= 1
	if first {
		needle := ""
		if len(words) == 1 {
			needle = strings.ToLower(words[0])
		}
		for _, v := range m.viewNames() {
			if strings.HasPrefix(strings.ToLower(v.Name), needle) {
				items = append(items, Completion{Value: v.Name, Desc: v.Desc})
			}
			for _, alias := range v.Aliases {
				// Aliases only once something is typed, so a bare ":" lists
				// each view once and leaves room for machctl's groups.
				if needle != "" && strings.HasPrefix(strings.ToLower(alias), needle) {
					items = append(items, Completion{Value: alias, Desc: v.Desc})
				}
			}
		}
	}
	if m.shell.Complete != nil && (first || m.shellLine(words)) {
		for _, item := range m.shell.Complete(m.ctx, words) {
			found := false
			for _, prior := range items {
				if strings.EqualFold(prior.Value, item.Value) {
					found = true
					break
				}
			}
			if !found {
				items = append(items, item)
			}
		}
	}
	if m.completionCache != nil {
		m.completionCache[input] = completionCacheEntry{at: time.Now(), items: items}
	}
	return items
}

func (m *Model) completePrompt(input string, backwards bool) (string, int) {
	items := m.popupCandidates()
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, item.Value)
	}
	if !m.completer.active || (input != m.completer.input && input != m.completer.output) {
		m.completer = completer{input: input, output: input, words: values, index: -1, active: true}
		if len(values) == 0 {
			return input, -1
		}
		if len(values) == 1 {
			out := replaceLastWord(input, values[0])
			return addCompletionSpace(out, values[0]), 0
		}
		prefix := commonPrefix(values)
		if prefix == lastPromptWord(input) {
			return input, -1
		}
		m.completer.output = replaceLastWord(input, prefix)
		return m.completer.output, -1
	}
	if len(values) == 0 {
		return input, -1
	}
	if backwards {
		m.completer.index = (m.completer.index - 1 + len(values)) % len(values)
	} else {
		m.completer.index = (m.completer.index + 1) % len(values)
	}
	value := values[m.completer.index]
	m.completer.output = addCompletionSpace(replaceLastWord(input, value), value)
	return m.completer.output, m.completer.index
}

func lastPromptWord(input string) string {
	if i := strings.LastIndexAny(input, " \t"); i >= 0 {
		return input[i+1:]
	}
	return input
}

func addCompletionSpace(input, value string) string {
	if strings.HasSuffix(input, " ") || strings.HasSuffix(value, "/") || strings.HasSuffix(value, "=") {
		return input
	}
	return input + " "
}

func (m Model) commandLines() []string {
	items := m.popupCandidates()
	limit := min(8, len(items))
	out := make([]string, 0, limit+2)
	if limit > 0 {
		w1, w2 := 0, 0
		for _, item := range items[:limit] {
			w1 = max(w1, lipgloss.Width(item.Value))
			w2 = max(w2, lipgloss.Width(item.Args))
		}
		w2 = min(w2, 36) // long flag lists stay readable; the usage line has them all
		for i, item := range items[:limit] {
			line := fmt.Sprintf("%-*s", w1, item.Value)
			if w2 > 0 {
				line += "  " + fmt.Sprintf("%-*s", w2, ansi.Truncate(item.Args, w2, "…"))
			}
			if item.Desc != "" {
				line += "  " + item.Desc
			}
			line = strings.TrimRight(line, " ")
			if i == m.completer.index {
				line = m.selectedStyle(line)
			} else {
				line = m.dim(line)
			}
			out = append(out, line)
		}
		if len(items) > limit {
			out = append(out, m.dim(fmt.Sprintf("… %d more", len(items)-limit)))
		}
	}
	words, _ := promptWords(m.command)
	if m.shell.Usage != nil {
		if usage := m.shell.Usage(words); usage != "" {
			out = append(out, m.dim(truncate(usage, m.width)))
		}
	}
	if m.shell.Command == nil {
		return append(out, ":"+m.command)
	}
	out = append(out, ":"+m.command+"\x1b[7m \x1b[0m")
	return out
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
	parts = append(parts, m.cyan("d")+" describe", m.cyan(":")+" command", m.cyan("?")+" help")
	s := strings.Join(parts, "  ")
	if lipgloss.Width(s) <= m.width {
		return s
	}
	return m.cyan("j/k") + " move  " + m.cyan(":") + " command  " + m.cyan("?") + " help"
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
	s := []string{m.bold("Mach dashboard help"), "", m.cyan("j/k arrows g/G ctrl-d/u") + " navigate", m.cyan("/") + " filter; " + m.cyan(":view [filter]") + " switches", m.cyan(":<machctl command>") + " runs it exactly as in a shell; Tab completes", m.cyan("↑/↓") + " command history", m.cyan("s x r D") + " VM actions (y confirms delete)", m.cyan("d") + " describe; " + m.cyan("enter o l") + " shell/logs", m.cyan("S R ? q") + " system VMs, refresh, help, quit"}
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
