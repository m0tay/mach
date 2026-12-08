package tui

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/m0tay/mach/internal/logx"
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
	index    int
	rows     []Row
	err      error
	duration time.Duration
}
type actionMsg struct {
	verb, label, name, text string
	err                     error
	duration                time.Duration
}
type shellMsg struct{ err error }
type jobOutputMsg struct {
	id   int
	data string
	done bool
	err  error
}
type jobTickMsg struct{}

var jobSpinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type completionCacheEntry struct {
	at    time.Time
	items []Completion
}
type clearStatusMsg struct{}
type viewState struct {
	resource        Resource
	table           *table
	err             error
	lastLoggedError string
}

type commandJob struct {
	id         int
	args       []string
	cmd        *exec.Cmd
	out        io.ReadCloser
	output     string
	running    bool
	paneOpened bool
	exitCode   int
	err        error
	started    time.Time
	updates    chan jobOutputMsg
	done       chan struct{}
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
	logFollow                 bool
	logJob                    int
	command                   string
	commandHistory            history
	completer                 completer
	shell                     Shell
	completionCache           map[string]completionCacheEntry
	jobs                      map[int]*commandJob
	nextJob                   int
	lastJob                   int
	statusUntil               time.Time
	spinner                   int
}

func NewModel(ctx context.Context, b Backend, version string) Model {
	if ctx == nil {
		ctx = context.Background()
	}
	r := newVMResource(b)
	return Model{ctx: ctx, b: b, version: version, width: 80, height: 24, busy: make(map[string]string), completionCache: make(map[string]completionCacheEntry), jobs: make(map[int]*commandJob), resources: []Resource{r}, views: []viewState{{resource: r, table: newTable("vm", r.Columns())}}}
}
func Run(ctx context.Context, b Backend, version string, opts Options) error {
	defer logx.Recover("tui")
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
func jobTick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return jobTickMsg{} })
}
func clearStatus() tea.Cmd {
	return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return clearStatusMsg{} })
}
func (m Model) load() tea.Cmd {
	i := m.current
	r := m.resources[i]
	return func() tea.Msg {
		started := time.Now()
		rows, err := r.List(m.ctx)
		return resourceMsg{i, rows, err, time.Since(started)}
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(0, x.Width), max(0, x.Height)
	case time.Time:
		return m, tea.Batch(m.load(), tick())
	case jobTickMsg:
		if m.hasRunningJobs() {
			m.spinner = (m.spinner + 1) % len(jobSpinner)
			return m, jobTick()
		}
	case jobOutputMsg:
		return m.jobOutput(x)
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
				if v.lastLoggedError != x.err.Error() {
					slog.Default().With("component", "tui").Error("view list failed", "view", v.resource.Name(), "error", x.err, "duration_ms", logx.Ms(x.duration))
					v.lastLoggedError = x.err.Error()
				}
			} else {
				v.err = nil
				v.lastLoggedError = ""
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
		outcome := "success"
		if x.err != nil {
			outcome = "error"
		}
		slog.Default().With("component", "tui").Info("row action", "view", m.resources[m.current].Name(), "label", x.label, "row_id", x.name, "outcome", outcome, "duration_ms", logx.Ms(x.duration))
		if x.err != nil {
			m.setStatus(x.err.Error(), true)
		} else {
			if x.text != "" {
				title := m.resources[m.current].Name() + ": " + x.label + " " + x.name
				if m.current == 0 && x.label == "logs" {
					title = "logs: " + x.name
				}
				// Not a job pane: forget the last job so its output and result
				// cannot land in this pane or be reported when it closes.
				m.mode, m.logs, m.logsName, m.paneTitle, m.logOffset, m.logJob = modeLogs, x.text, x.name, title, 0, 0
			}
			m.setStatus(x.label+" "+x.name, false)
		}
		return m, tea.Batch(m.load(), clearStatus())
	case clearStatusMsg:
		if m.statusUntil.IsZero() || time.Now().After(m.statusUntil) {
			m.clearStatus()
		}
	case tea.KeyMsg:
		m.clearStatus()
		return m.handleKey(x.Key())
	}
	return m, nil
}

func (m Model) handleKey(k tea.Key) (tea.Model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		if m.mode == modeLogs {
			m.interruptJob(m.logJob)
			return m, nil
		}
		m.interruptJobs()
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
			// The pane hides the status line, so report a finished job's
			// result on the table it returns to.
			if j := m.jobs[m.logJob]; j != nil && !j.running {
				m.setJobStatus(j)
				return m, clearStatus()
			}
		case "j", "down":
			m.logFollow = false
			m.logOffset = min(lines-1, m.logOffset+1)
		case "k", "up":
			m.logFollow = false
			m.logOffset = max(0, m.logOffset-1)
		case "g":
			m.logFollow = false
			m.logOffset = 0
		case "G":
			m.logFollow = true
			m.logOffset = max(0, lines-max(1, m.height-3))
		case ":":
			m.mode, m.command = modeCommand, ""
			m.completer.reset()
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
	if key == "!" {
		return m.reopenLastJob()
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
			if m.shell.Command == nil {
				m.setStatus("command execution unavailable", true)
				return m, clearStatus()
			}
			return m.startJob(args)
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

func (m Model) startJob(args []string) (tea.Model, tea.Cmd) {
	cmd := m.shell.Command(args)
	if cmd == nil {
		m.setStatus("command execution unavailable", true)
		return m, clearStatus()
	}
	_, requestID := logx.WithRequestID(m.ctx, logx.RequestID(m.ctx))
	cmd.Env = append(cmd.Env, "MACH_REQUEST_ID="+requestID)
	slog.Default().With("component", "tui").Info("job start", "args", args, "request_id", requestID)
	out, in, err := os.Pipe()
	if err != nil {
		m.setStatus(err.Error(), true)
		return m, clearStatus()
	}
	cmd.Stdout, cmd.Stderr = in, in
	cmd.Stdin = strings.NewReader("")
	if err := cmd.Start(); err != nil {
		_ = out.Close()
		_ = in.Close()
		m.setStatus(err.Error(), true)
		return m, clearStatus()
	}
	_ = in.Close()
	m.nextJob++
	job := &commandJob{id: m.nextJob, args: append([]string(nil), args...), cmd: cmd, out: out, running: true, started: time.Now(), updates: make(chan jobOutputMsg, 16), done: make(chan struct{})}
	m.jobs[job.id], m.lastJob = job, job.id
	go readJob(job, out)
	return m, tea.Batch(readJobMessage(job), jobTick())
}

func readJob(job *commandJob, out io.ReadCloser) {
	defer out.Close()
	buf := make([]byte, 4096)
	for {
		n, err := out.Read(buf)
		if n > 0 {
			job.updates <- jobOutputMsg{id: job.id, data: string(buf[:n])}
		}
		if err != nil {
			waitErr := job.cmd.Wait()
			job.updates <- jobOutputMsg{id: job.id, done: true, err: waitErr}
			close(job.done)
			return
		}
	}
}

func readJobMessage(job *commandJob) tea.Cmd {
	return func() tea.Msg { return <-job.updates }
}

func (m Model) jobOutput(x jobOutputMsg) (tea.Model, tea.Cmd) {
	job := m.jobs[x.id]
	if job == nil {
		return m, nil
	}
	if x.data != "" {
		job.output = capJobOutput(job.output + expandTabs(x.data, job.output))
		// Open the pane only from the table; never yank the user out of a
		// prompt, filter or another pane ("!" opens it later).
		if x.id == m.lastJob && !job.paneOpened && m.mode == modeList && !m.help {
			m.openJobPane(job)
		}
		if m.mode == modeLogs && m.logJob == x.id && m.logFollow {
			m.logs = job.output
			m.logOffset = m.logBottom()
		}
	}
	if x.done {
		job.running, job.err = false, x.err
		if job.cmd.ProcessState != nil {
			job.exitCode = job.cmd.ProcessState.ExitCode()
		}
		if job.exitCode == 0 && x.err != nil {
			job.exitCode = 1
		}
		attrs := []any{"args", job.args, "exit_code", job.exitCode, "duration_ms", logx.Ms(time.Since(job.started))}
		if job.exitCode != 0 || x.err != nil {
			attrs = append(attrs, "output_tail", lastOutputLines(job.output, 20))
		}
		slog.Default().With("component", "tui").Info("job end", attrs...)
		if m.mode == modeLogs && m.logJob == x.id {
			m.logs, m.paneTitle = job.output, m.jobTitle(job)
		}
		m.setJobStatus(job)
		return m, tea.Batch(m.load(), clearStatus())
	}
	return m, readJobMessage(job)
}

func lastOutputLines(text string, count int) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return strings.Join(lines, "\n")
}

func capJobOutput(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) > 5000 {
		lines = lines[len(lines)-5000:]
	}
	return strings.Join(lines, "\n")
}

func (m Model) hasRunningJobs() bool {
	for _, j := range m.jobs {
		if j.running {
			return true
		}
	}
	return false
}
func (m Model) jobTitle(j *commandJob) string {
	title := "machctl " + strings.Join(j.args, " ")
	if j.running {
		return title + " · running…"
	}
	return fmt.Sprintf("%s · exit %d", title, j.exitCode)
}
func (m *Model) logBottom() int { return max(0, strings.Count(m.logs, "\n")+1-max(1, m.height-2)) }
func (m *Model) openJobPane(j *commandJob) {
	m.mode, m.logJob, m.logs, m.paneTitle, m.logFollow = modeLogs, j.id, j.output, m.jobTitle(j), true
	m.logOffset = m.logBottom()
	j.paneOpened = true
}
func (m Model) reopenLastJob() (tea.Model, tea.Cmd) {
	if j := m.jobs[m.lastJob]; j != nil && j.output != "" {
		m.openJobPane(j)
	}
	return m, nil
}
func (m *Model) interruptJob(id int) {
	if j := m.jobs[id]; j != nil && j.running && j.cmd.Process != nil {
		_ = j.cmd.Process.Signal(os.Interrupt)
		go func() {
			select {
			case <-j.done:
			case <-time.After(2 * time.Second):
				_ = j.out.Close()
				_ = j.cmd.Process.Kill()
			}
		}()
	}
}
func (m *Model) interruptJobs() {
	for id := range m.jobs {
		m.interruptJob(id)
	}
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
		started := time.Now()
		text, err := a.Run(m.ctx, row)
		return actionMsg{label: a.Label, name: row.ID, text: text, err: err, duration: time.Since(started)}
	}
}
func (m Model) describe(row Row) (tea.Model, tea.Cmd) {
	return m, func() tea.Msg {
		started := time.Now()
		text, err := m.resources[m.current].Describe(m.ctx, row)
		return actionMsg{label: "describe", name: row.ID, text: text, err: err, duration: time.Since(started)}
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

// setJobStatus shows a finished job's result for five seconds.
func (m *Model) setJobStatus(j *commandJob) {
	if j.exitCode == 0 && j.err == nil {
		m.setStatus("✓ machctl "+strings.Join(j.args, " "), false)
	} else {
		m.setStatus(fmt.Sprintf("✗ machctl %s · exit %d", strings.Join(j.args, " "), j.exitCode), true)
	}
	m.statusUntil = time.Now().Add(5 * time.Second)
}
func (m *Model) clearStatus() { m.status = ""; m.statusError = false }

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
	if m.hasRunningJobs() {
		var job *commandJob
		for _, j := range m.jobs {
			if j.running && (job == nil || j.id > job.id) {
				job = j
			}
		}
		line := m.cyan(jobSpinner[m.spinner%len(jobSpinner)]) + " machctl " + strings.Join(job.args, " ")
		if hints := m.hints(); lipgloss.Width(line)+2+lipgloss.Width(hints) <= m.width {
			line += strings.Repeat(" ", max(2, m.width-lipgloss.Width(line)-lipgloss.Width(hints))) + hints
		}
		return []string{line}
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
	out = append(out, m.cyan("j/k")+" scroll  "+m.cyan("G")+" follow  "+m.cyan("ctrl+c")+" stop  "+m.cyan("q")+" back")
	return strings.Join(fitLines(out[:min(len(out), h)], w), "\n")
}
func (m Model) helpView(w, h int) string {
	s := []string{m.bold("Mach dashboard help"), "", m.cyan("j/k arrows g/G ctrl-d/u") + " navigate", m.cyan("/") + " filter; " + m.cyan(":view [filter]") + " switches", m.cyan(":<machctl command>") + " runs in the background with output in a pane; Tab completes", m.cyan("↑/↓") + " command history", m.cyan("s x r D") + " VM actions (y confirms delete)", m.cyan("d") + " describe; " + m.cyan("enter o l") + " shell/logs", m.cyan("!") + " last output; ctrl+c in the pane stops the command", m.cyan("S R ? q") + " system VMs, refresh, help, quit"}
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

// expandTabs turns tabs into spaces at 8-column stops, so tabular machctl
// output (system logs, config) stays aligned in the pane. prior is the text
// already shown, used to find the column the new chunk starts at.
func expandTabs(chunk, prior string) string {
	if !strings.Contains(chunk, "\t") {
		return chunk
	}
	col := len([]rune(prior[strings.LastIndex(prior, "\n")+1:]))
	var b strings.Builder
	for _, r := range chunk {
		switch r {
		case '\t':
			n := 8 - col%8
			b.WriteString(strings.Repeat(" ", n))
			col += n
		case '\n':
			b.WriteRune(r)
			col = 0
		default:
			b.WriteRune(r)
			col++
		}
	}
	return b.String()
}

// dashboardFocus identifies the pane that owns navigation keys. The legacy
// Model above remains only until cmd/mach switches to RunDashboard.
type dashboardFocus uint8

const (
	dashboardNavigation dashboardFocus = iota
	dashboardList
	dashboardInspector
)

const (
	dashboardInvalidateDelay = 100 * time.Millisecond
	dashboardDetailDelay     = 120 * time.Millisecond
	dashboardReconcileDelay  = 30 * time.Second
	dashboardEventLimit      = 500
)

var dashboardReconnectDelays = [...]time.Duration{250 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second}

type dashboardView struct {
	resource       Resource
	table          *tableModel
	generation     uint64
	detail         uint64
	poll           uint64
	loading        bool
	invalidating   bool
	pending        bool
	lastSuccessful time.Time
}

type dashboardLoadMsg struct {
	index      int
	generation uint64
	rows       []Row
	err        error
	at         time.Time
}

type dashboardInvalidateMsg struct{ index int }

type dashboardDetailDelayMsg struct {
	index      int
	generation uint64
	row        Row
}

type dashboardDetailMsg struct {
	index      int
	generation uint64
	rowID      string
	text       string
	err        error
	at         time.Time
}

type dashboardPollMsg struct {
	index      int
	generation uint64
}

type dashboardEventOpenMsg struct {
	stream EventStream
	err    error
	at     time.Time
}

type dashboardEventMsg struct {
	event Event
	err   error
	at    time.Time
}

type dashboardReconnectMsg struct{ generation uint64 }
type dashboardReconcileMsg struct{ generation uint64 }
type dashboardSplashMsg struct{ at time.Time }
type dashboardNotificationMsg struct{ generation uint64 }

type dashboardActionMsg struct {
	index     int
	operation string
	action    Action
	row       Row
	result    ActionResult
	err       error
	at        time.Time
}

type dashboardNotification struct {
	text       string
	severity   string
	generation uint64
}

type dashboardPendingAction struct {
	action Action
	row    Row
	values Values
}

// dashboardModel composes the package's resource, pane, overlay, job and
// operation models. Domain RPCs remain behind Resource and DashboardBackend.
type dashboardModel struct {
	ctx     context.Context
	backend DashboardBackend
	version string
	theme   Theme
	clock   Clock
	keys    KeyMap
	shell   Shell
	now     time.Time

	width, height int
	views         []dashboardView
	current       int
	focus         dashboardFocus
	detailOnly    bool

	inspector *textPane
	output    *textPane
	overlays  overlayStack
	pending   dashboardPendingAction

	filtering  bool
	filter     string
	command    bool
	cmdline    commandLine
	candidates []Completion
	usage      string
	pendingRaw []string

	jobs          jobsModel
	operations    operationModel
	operationTick bool
	outputJob     int
	outputVisible bool
	cancels       map[string]context.CancelFunc

	eventStream       EventStream
	events            []Event
	eventCursor       uint64
	eventConnected    bool
	eventErr          error
	reconnectAttempt  int
	reconnect         uint64
	reconcile         uint64
	outOfRangeRestart bool

	notification dashboardNotification
	splash       splashModel
}

// RunDashboard starts the pane-based dashboard. Workload resources supplied
// in Options follow the controller-owned core resources.
func RunDashboard(ctx context.Context, backend DashboardBackend, version string, opts Options) error {
	defer logx.Recover("tui")
	model := newDashboardModel(ctx, backend, version, opts)
	_, err := tea.NewProgram(model, tea.WithContext(model.ctx)).Run()
	return err
}

func newDashboardModel(ctx context.Context, backend DashboardBackend, version string, opts Options) dashboardModel {
	if ctx == nil {
		ctx = context.Background()
	}
	clock := opts.Clock
	if clock == nil {
		clock = RealClock{}
	}
	keys := opts.KeyMap
	if len(keys.bindings) == 0 {
		keys = DefaultKeyMap()
	}
	theme := opts.Theme
	resources := append(CoreResources(backend), opts.Resources...)
	views := make([]dashboardView, 0, len(resources))
	for _, resource := range resources {
		views = append(views, dashboardView{resource: resource, table: newTable(resource.Name(), resource.Columns()), loading: true, generation: 1})
	}
	now := clock.Now()
	model := dashboardModel{
		ctx: ctx, backend: backend, version: version, theme: theme, clock: clock, keys: keys, shell: opts.Shell, now: now,
		width: 80, height: 24, views: views, focus: dashboardList,
		inspector: newTextPane("INSPECTOR"), output: newTextPane("OUTPUT"),
		jobs: newJobsModel(clock), operations: newOperationModel(clock, theme), cancels: make(map[string]context.CancelFunc),
	}
	model.splash = newSplash(clock, theme, model.width, model.height)
	return model
}

func (m dashboardModel) Init() tea.Cmd {
	commands := make([]tea.Cmd, 0, len(m.views)+3)
	for i := range m.views {
		commands = append(commands, m.loadCommand(i, m.views[i].generation))
	}
	if m.backend != nil {
		commands = append(commands, m.openEventsCommand(0))
	}
	if tick := m.splashCommand(); tick != nil {
		commands = append(commands, tick)
	}
	if poll := m.pollCommand(m.current); poll != nil {
		commands = append(commands, poll)
	}
	return tea.Batch(commands...)
}

func (m dashboardModel) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	return view
}

func (m dashboardModel) loadCommand(index int, generation uint64) tea.Cmd {
	if index < 0 || index >= len(m.views) {
		return nil
	}
	resource, ctx, clock := m.views[index].resource, m.ctx, m.clock
	return func() tea.Msg {
		rows, err := resource.List(ctx)
		return dashboardLoadMsg{index: index, generation: generation, rows: rows, err: err, at: clock.Now()}
	}
}

func (m dashboardModel) openEventsCommand(cursor uint64) tea.Cmd {
	backend, ctx, clock := m.backend, m.ctx, m.clock
	if backend == nil {
		return nil
	}
	return func() tea.Msg {
		stream, err := backend.WatchEvents(ctx, cursor)
		return dashboardEventOpenMsg{stream: stream, err: err, at: clock.Now()}
	}
}

func (m dashboardModel) receiveEventCommand() tea.Cmd {
	stream, clock := m.eventStream, m.clock
	if stream == nil {
		return nil
	}
	return func() tea.Msg {
		event, err := stream.Recv()
		return dashboardEventMsg{event: event, err: err, at: clock.Now()}
	}
}

func afterDashboard(clock Clock, delay time.Duration, message func(time.Time) tea.Msg) tea.Cmd {
	if clock == nil {
		return nil
	}
	ch := clock.After(delay)
	return func() tea.Msg { return message(<-ch) }
}

func (m dashboardModel) splashCommand() tea.Cmd {
	ch := m.splash.nextTick()
	if ch == nil {
		return nil
	}
	return func() tea.Msg { return dashboardSplashMsg{at: <-ch} }
}

func (m dashboardModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(0, msg.Width), max(0, msg.Height)
		m.splash.width, m.splash.height = m.width, m.height
		if !layoutFor(m.width, m.height).DetailOnly {
			m.detailOnly = false
		}
		return m, nil
	case tea.KeyMsg:
		m.splash.dismiss()
		return m.updateKey(msg.Key())
	case dashboardSplashMsg:
		m.now = msg.at
		m.splash.update(msg.at)
		return m, m.splashCommand()
	case dashboardLoadMsg:
		return m.updateLoad(msg)
	case dashboardInvalidateMsg:
		return m.updateInvalidation(msg.index)
	case dashboardDetailDelayMsg:
		return m.updateDetailDelay(msg)
	case dashboardDetailMsg:
		return m.updateDetail(msg)
	case dashboardPollMsg:
		return m.updatePoll(msg)
	case dashboardEventOpenMsg:
		return m.updateEventOpen(msg)
	case dashboardEventMsg:
		return m.updateEvent(msg)
	case dashboardReconnectMsg:
		if msg.generation != m.reconnect || m.eventConnected {
			return m, nil
		}
		return m, m.openEventsCommand(m.eventCursor)
	case dashboardReconcileMsg:
		return m.updateReconcile(msg)
	case dashboardNotificationMsg:
		if msg.generation == m.notification.generation && m.notification.severity != "error" {
			m.notification = dashboardNotification{}
		}
		return m, nil
	case dashboardActionMsg:
		return m.updateAction(msg)
	case operationTickMsg:
		m.now, m.operationTick = msg.at, false
		m.operations.update(msg)
		return m, m.nextOperationTick()
	case jobsMessage, jobsKillMsg, interactiveDoneMsg:
		return m.updateJobs(message)
	default:
		return m, nil
	}
}

func (m dashboardModel) updateLoad(msg dashboardLoadMsg) (tea.Model, tea.Cmd) {
	if msg.index < 0 || msg.index >= len(m.views) {
		return m, nil
	}
	view := &m.views[msg.index]
	if msg.generation != view.generation {
		return m, nil
	}
	m.now, view.loading = msg.at, false
	if msg.err != nil {
		view.table.setLoadError(msg.err, msg.at)
		m.notify(msg.err.Error(), "error")
	} else {
		view.table.setRows(msg.rows)
		view.lastSuccessful = msg.at
		m.splash.dismiss()
		if m.notification.severity == "error" {
			m.notification = dashboardNotification{}
		}
	}

	var commands []tea.Cmd
	if view.pending {
		view.pending = false
		if cmd := m.invalidate(msg.index); cmd != nil {
			commands = append(commands, cmd)
		}
	}
	if msg.index == m.current {
		if cmd := m.scheduleDetail(); cmd != nil {
			commands = append(commands, cmd)
		}
	}
	if events, ok := view.resource.(*dashboardEventResource); ok {
		events.SetEvents(m.events)
		rows, _ := events.List(m.ctx)
		view.table.setRows(rows)
	}
	return m, tea.Batch(commands...)
}

func (m *dashboardModel) invalidate(index int) tea.Cmd {
	if index < 0 || index >= len(m.views) {
		return nil
	}
	view := &m.views[index]
	if view.loading {
		view.pending = true
		return nil
	}
	if view.invalidating {
		return nil
	}
	view.invalidating = true
	return afterDashboard(m.clock, dashboardInvalidateDelay, func(time.Time) tea.Msg { return dashboardInvalidateMsg{index: index} })
}

func (m dashboardModel) updateInvalidation(index int) (tea.Model, tea.Cmd) {
	if index < 0 || index >= len(m.views) {
		return m, nil
	}
	view := &m.views[index]
	view.invalidating = false
	if view.loading {
		view.pending = true
		return m, nil
	}
	view.loading = true
	view.generation++
	return m, m.loadCommand(index, view.generation)
}

func (m *dashboardModel) scheduleDetail() tea.Cmd {
	if m.current < 0 || m.current >= len(m.views) {
		return nil
	}
	view := &m.views[m.current]
	row, ok := view.table.selectedRow()
	if !ok {
		view.detail++
		m.inspector.setTitle("INSPECTOR")
		m.inspector.setText("")
		return nil
	}
	view.detail++
	generation, index := view.detail, m.current
	m.inspector.setTitle(row.ID)
	m.inspector.setText("Loading details…")
	return afterDashboard(m.clock, dashboardDetailDelay, func(time.Time) tea.Msg {
		return dashboardDetailDelayMsg{index: index, generation: generation, row: row}
	})
}

func (m dashboardModel) updateDetailDelay(msg dashboardDetailDelayMsg) (tea.Model, tea.Cmd) {
	if msg.index != m.current || msg.index < 0 || msg.index >= len(m.views) || msg.generation != m.views[msg.index].detail {
		return m, nil
	}
	resource, ctx, clock := m.views[msg.index].resource, m.ctx, m.clock
	return m, func() tea.Msg {
		text, err := resource.Describe(ctx, msg.row)
		return dashboardDetailMsg{index: msg.index, generation: msg.generation, rowID: msg.row.ID, text: text, err: err, at: clock.Now()}
	}
}

func (m dashboardModel) updateDetail(msg dashboardDetailMsg) (tea.Model, tea.Cmd) {
	if msg.index != m.current || msg.index < 0 || msg.index >= len(m.views) || msg.generation != m.views[msg.index].detail {
		return m, nil
	}
	row, ok := m.views[msg.index].table.selectedRow()
	if !ok || row.ID != msg.rowID {
		return m, nil
	}
	m.now = msg.at
	m.inspector.setTitle(row.ID)
	if msg.err != nil {
		m.inspector.setText("Unable to load details: " + msg.err.Error() + "\nR retry")
		return m, nil
	}
	m.inspector.setText(msg.text)
	return m, nil
}

func (m *dashboardModel) pollCommand(index int) tea.Cmd {
	if index < 0 || index >= len(m.views) {
		return nil
	}
	refreshing, ok := m.views[index].resource.(RefreshingResource)
	if !ok || refreshing.RefreshPolicy().VisibleEvery <= 0 {
		return nil
	}
	m.views[index].poll++
	generation := m.views[index].poll
	delay := refreshing.RefreshPolicy().VisibleEvery
	return afterDashboard(m.clock, delay, func(time.Time) tea.Msg { return dashboardPollMsg{index: index, generation: generation} })
}

func (m dashboardModel) updatePoll(msg dashboardPollMsg) (tea.Model, tea.Cmd) {
	if msg.index != m.current || msg.index < 0 || msg.index >= len(m.views) || msg.generation != m.views[msg.index].poll {
		return m, nil
	}
	return m, tea.Batch(m.invalidate(msg.index), m.pollCommand(msg.index))
}
