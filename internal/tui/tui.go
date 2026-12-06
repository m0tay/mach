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
)

type loadedMsg struct {
	vms     []VM
	engines []Engine
	err     error
}
type actionMsg struct {
	verb, name string
	err        error
}
type logsMsg struct {
	name, text string
	err        error
}
type clearStatusMsg struct{}

// Model is the dashboard state. NewModel is useful to embedders and unit tests.
type Model struct {
	ctx            context.Context
	b              Backend
	version        string
	vms            []VM
	engines        []Engine
	selected       int
	showSystem     bool
	filter         string
	filterInput    string
	mode           mode
	help           bool
	width, height  int
	status         string
	statusError    bool
	busy           map[string]string
	confirmName    string
	logsName, logs string
	logOffset      int
}

// NewModel creates an unstarted dashboard model.
func NewModel(ctx context.Context, b Backend, version string) Model {
	if ctx == nil {
		ctx = context.Background()
	}
	return Model{ctx: ctx, b: b, version: version, width: 80, height: 24, busy: make(map[string]string)}
}

// Run starts the interactive dashboard.
// Run starts the dashboard. The built-in VM view comes first; extra adds
// the other resource views (Docker, Kubernetes, controller status).
func Run(ctx context.Context, b Backend, version string, extra ...Resource) error {
	_ = extra // wired in by the dashboard engine task
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := tea.NewProgram(NewModel(ctx, b, version), tea.WithContext(ctx)).Run()
	return err
}

func (m Model) Init() tea.Cmd { return tea.Batch(m.load(), tick()) }
func tick() tea.Cmd           { return tea.Tick(refreshEvery, func(time.Time) tea.Msg { return time.Now() }) }
func clearStatus() tea.Cmd {
	return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return clearStatusMsg{} })
}

func (m Model) load() tea.Cmd {
	return func() tea.Msg {
		vms, engines, err := m.b.List(m.ctx)
		return loadedMsg{vms, engines, err}
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(0, x.Width), max(0, x.Height)
	case time.Time:
		return m, tea.Batch(m.load(), tick())
	case loadedMsg:
		if x.err != nil {
			m.setStatus(x.err.Error(), true)
			return m, clearStatus()
		}
		name := m.selectedVMName()
		m.vms, m.engines = x.vms, x.engines
		m.selected = m.indexOf(name)
		m.clampSelection()
	case actionMsg:
		delete(m.busy, x.name)
		if x.err != nil {
			m.setStatus(x.err.Error(), true)
		} else {
			m.setStatus(x.verb+" "+x.name, false)
		}
		return m, tea.Batch(m.load(), clearStatus())
	case clearStatusMsg:
		m.clearStatus()
	case logsMsg:
		if x.err != nil {
			m.setStatus(x.err.Error(), true)
			return m, nil
		}
		m.mode, m.logsName, m.logs, m.logOffset = modeLogs, x.name, x.text, 0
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
	if m.mode == modeList && key == "q" {
		return m, tea.Quit
	}
	switch m.mode {
	case modeFilter:
		switch key {
		case "enter":
			m.filter, m.mode = m.filterInput, modeList
			m.filterInput = ""
			m.clampSelection()
		case "esc":
			m.filterInput, m.mode = "", modeList
			m.clampSelection()
		case "backspace":
			if n := len(m.filterInput); n > 0 {
				m.filterInput = m.filterInput[:n-1]
			}
			m.clampSelection()
		default:
			if k.Text != "" {
				m.filterInput += k.Text
				m.clampSelection()
			}
		}
		return m, nil
	case modeConfirmDelete:
		m.mode = modeList
		if key == "y" && m.confirmName != "" {
			return m.do("delete", m.confirmName)
		}
		m.confirmName = ""
		return m, nil
	case modeLogs:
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
	switch key {
	case "?":
		m.help = true
	case "esc":
		if m.filter != "" {
			m.filter = ""
			m.clampSelection()
		}
	case "/":
		m.mode, m.filterInput = modeFilter, m.filter
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "g":
		m.selected = 0
	case "G":
		m.selected = len(m.visible()) - 1
		m.clampSelection()
	case "ctrl+d":
		m.move(max(1, m.height/2))
	case "ctrl+u":
		m.move(-max(1, m.height/2))
	case "S":
		m.showSystem = !m.showSystem
		m.clampSelection()
	case "R":
		return m, m.load()
	case "s", "x", "r":
		if vm, ok := m.selectedVM(); ok {
			verb := map[string]string{"s": "start", "x": "stop", "r": "restart"}[key]
			return m.do(verb, vm.Name)
		}
	case "D":
		if vm, ok := m.selectedVM(); ok {
			if vm.System {
				m.setStatus("system VMs cannot be deleted", true)
			} else {
				m.mode, m.confirmName = modeConfirmDelete, vm.Name
			}
		}
	case "l":
		if vm, ok := m.selectedVM(); ok {
			return m, m.getLogs(vm.Name)
		}
	case "enter", "o":
		if vm, ok := m.selectedVM(); ok {
			if cmd := m.b.ShellCommand(vm.Name); cmd != nil {
				return m, tea.ExecProcess(cmd, func(err error) tea.Msg { return actionMsg{"shell", vm.Name, err} })
			}
		}
	}
	return m, nil
}

func (m Model) do(verb, name string) (tea.Model, tea.Cmd) {
	m.busy[name] = verb + "ing…"
	return m, func() tea.Msg {
		var err error
		switch verb {
		case "start":
			err = m.b.Start(m.ctx, name)
		case "stop":
			err = m.b.Stop(m.ctx, name)
		case "restart":
			err = m.b.Restart(m.ctx, name)
		case "delete":
			err = m.b.Delete(m.ctx, name)
		}
		return actionMsg{verb, name, err}
	}
}
func (m Model) getLogs(name string) tea.Cmd {
	return func() tea.Msg { s, err := m.b.Logs(m.ctx, name); return logsMsg{name, s, err} }
}
func (m *Model) move(n int) { m.selected += n; m.clampSelection() }
func (m *Model) clampSelection() {
	v := m.visible()
	if len(v) == 0 {
		m.selected = 0
	} else {
		m.selected = min(max(0, m.selected), len(v)-1)
	}
}
func (m Model) selectedVMName() string {
	if v, ok := m.selectedVM(); ok {
		return v.Name
	}
	return ""
}
func (m Model) selectedVM() (VM, bool) {
	v := m.visible()
	if m.selected >= 0 && m.selected < len(v) {
		return v[m.selected], true
	}
	return VM{}, false
}
func (m Model) indexOf(name string) int {
	for i, v := range m.visible() {
		if v.Name == name {
			return i
		}
	}
	return 0
}
func (m Model) visible() []VM {
	out := make([]VM, 0, len(m.vms))
	needle := strings.ToLower(m.filter)
	if m.mode == modeFilter {
		needle = strings.ToLower(m.filterInput)
	}
	for _, v := range m.vms {
		if (!m.showSystem && v.System) || !strings.Contains(strings.ToLower(v.Name), needle) {
			continue
		}
		out = append(out, v)
	}
	return out
}
func (m *Model) setStatus(s string, bad bool) { m.status, m.statusError = s, bad }
func (m *Model) clearStatus()                 { m.status = ""; m.statusError = false }

// View draws on the alternate screen: the dashboard starts on a clean screen
// and the shell's previous output comes back untouched when it exits.
func (m Model) View() tea.View {
	v := tea.NewView(m.view())
	v.AltScreen = true
	return v
}

func (m Model) view() string {
	w := max(1, m.width)
	h := max(1, m.height)
	if m.help {
		return m.helpView(w, h)
	}
	if m.mode == modeLogs {
		return m.logsView(w, h)
	}
	running := 0
	for _, v := range m.vms {
		if v.State == "running" {
			running++
		}
	}
	header := m.bold("mach "+m.version) + strings.Repeat(" ", max(1, w-lipgloss.Width("mach "+m.version)-len(fmt.Sprintf("%d running / %d VMs", running, len(m.vms))))) + m.dim(fmt.Sprintf("%d running / %d VMs", running, len(m.vms)))
	columns := tableColumns(w)
	lines := []string{header, m.bold(renderColumns(columns, "NAME", "STATE", "DISTRO", "CPUS", "MEMORY", "IP"))}
	for i, v := range m.visible() {
		state := v.State
		if b := m.busy[v.Name]; b != "" {
			state = b
		}
		row := renderColumns(columns, v.Name, m.stateStyle(state), v.Distro, fmt.Sprintf("%d", v.CPUs), fmt.Sprintf("%d MiB", v.MemoryMiB), v.IP)
		if i == m.selected {
			row = m.selectedStyle(row)
		}
		lines = append(lines, truncate(row, w))
	}
	if vm, ok := m.selectedVM(); ok {
		lines = append(lines, m.dim(fmt.Sprintf("name: %s  distro: %s  state: %s  ip: %s", vm.Name, vm.Distro, vm.State, vm.IP)))
		lines = append(lines, m.dim(fmt.Sprintf("cpus: %d  memory: %d MiB  disk: %d GiB  default: %t  system: %t", vm.CPUs, vm.MemoryMiB, vm.DiskGiB, vm.Default, vm.System)))
	}
	if len(m.engines) > 0 {
		p := make([]string, 0, len(m.engines))
		for _, e := range m.engines {
			p = append(p, e.Name+" "+m.stateStyle(e.State))
		}
		lines = append(lines, strings.Join(p, " · "))
	}
	if m.mode == modeFilter {
		lines = append(lines, "filter: "+m.filterInput+" (enter applies, esc cancels)")
	} else if m.mode == modeConfirmDelete {
		lines = append(lines, "Delete "+m.confirmName+"? type y to confirm")
	} else if m.filter != "" {
		lines = append(lines, "filter: "+m.filter+" (esc clears)")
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
	if m.width < 40 {
		return m.cyan("?") + " help  " + m.cyan("q") + " quit"
	}
	if m.width < 80 {
		return m.cyan("j/k") + " move  " + m.cyan("/") + " filter  " + m.cyan("?") + " help  " + m.cyan("q") + " quit"
	}
	return m.cyan("j/k") + " move  " + m.cyan("/") + " filter  " + m.cyan("s/x/r") + " action  " + m.cyan("enter") + " shell  " + m.cyan("l") + " logs  " + m.cyan("?") + " help  " + m.cyan("q") + " quit"
}
func (m Model) logsView(w, h int) string {
	lines := strings.Split(m.logs, "\n")
	start := min(max(0, m.logOffset), max(0, len(lines)-1))
	end := min(len(lines), start+max(1, h-2))
	out := []string{m.bold("logs: " + m.logsName)}
	out = append(out, lines[start:end]...)
	for len(out) < max(1, h-1) {
		out = append(out, "")
	}
	out = append(out, m.cyan("j/k")+" scroll  "+m.cyan("g/G")+" top/bottom  "+m.cyan("q")+" back")
	return strings.Join(fitLines(out[:min(len(out), h)], w), "\n")
}
func (m Model) helpView(w, h int) string {
	s := []string{m.bold("Mach dashboard help"), "", m.cyan("j/k arrows g/G ctrl-d/u") + " navigate", m.cyan("/") + " filter by name; enter applies, esc clears", m.cyan("s x r D") + " start, stop, restart, delete (y confirms)", m.cyan("enter o l") + " shell, logs", m.cyan("S R ? q") + " system VMs, refresh, help, quit"}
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

type tableColumn struct {
	width int
}

func tableColumns(w int) []tableColumn {
	columns := []tableColumn{{18}, {10}, {10}}
	used := 18 + 1 + 10 + 1 + 10
	for _, width := range []int{4, 8, 15} { // CPUS, MEMORY, then IP (fits a full IPv4 address).
		if used+1+width <= w {
			columns = append(columns, tableColumn{width})
			used += 1 + width
		}
	}
	if len(columns) == 3 && w > used {
		columns[2].width += w - used
	}
	return columns
}

func renderColumns(columns []tableColumn, values ...string) string {
	var b strings.Builder
	for i, column := range columns {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(pad(truncate(values[i], column.width), column.width))
	}
	return b.String()
}

func fitLines(lines []string, width int) []string {
	for i := range lines {
		lines[i] = truncate(lines[i], width)
	}
	return lines
}
func pad(s string, width int) string { return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s))) }
func noColor() bool                  { return os.Getenv("NO_COLOR") != "" }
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
	case "starting", "stopping", "restarting", "starting…", "stopping…", "restarting…":
		return m.yellow(s)
	case "error", "failed":
		return m.red(s)
	case "stopped":
		return m.dim(s)
	}
	return s
}
func (m Model) selectedStyle(s string) string {
	return m.style(s, func(x lipgloss.Style) lipgloss.Style { return x.Reverse(true) })
}
