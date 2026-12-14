package tui

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// This file completes dashboardModel: key routing, overlays, actions, the
// controller event stream, jobs, and the pane compositor.

var dashboardPrimaryViews = []string{"vm", "network", "engine", "events"}

func (m *dashboardModel) notify(text, severity string) tea.Cmd {
	m.notification.generation++
	m.notification.text, m.notification.severity = text, severity
	if severity == "error" {
		return nil
	}
	hold := 2 * time.Second
	if severity == "warning" {
		hold = 5 * time.Second
	}
	generation := m.notification.generation
	return afterDashboard(m.clock, hold, func(time.Time) tea.Msg { return dashboardNotificationMsg{generation: generation} })
}

func (m *dashboardModel) nextOperationTick() tea.Cmd {
	if m.operationTick || !m.operations.active() {
		return nil
	}
	cmd := m.operations.nextTick()
	if cmd != nil {
		m.operationTick = true
	}
	return cmd
}

func (m *dashboardModel) viewIndex(name string) int {
	for i, view := range m.views {
		if view.resource.Name() == name {
			return i
		}
	}
	return -1
}

func (m *dashboardModel) viewNames() []ViewName {
	names := make([]ViewName, 0, len(m.views))
	for _, view := range m.views {
		names = append(names, ViewName{Name: view.resource.Name(), Aliases: view.resource.Aliases()})
	}
	return names
}

func (m *dashboardModel) switchView(index int) tea.Cmd {
	if index < 0 || index >= len(m.views) || index == m.current {
		return nil
	}
	m.current, m.filter, m.filtering, m.detailOnly = index, "", false, false
	m.views[index].table.setFilter("")
	return tea.Batch(m.invalidate(index), m.scheduleDetail(), m.pollCommand(index))
}

func (m *dashboardModel) currentView() *dashboardView { return &m.views[m.current] }

func (m *dashboardModel) currentActions() []Action {
	resource := m.currentView().resource
	actions := append([]Action(nil), resource.Actions()...)
	if global, ok := resource.(GlobalActionResource); ok {
		actions = append(actions, global.GlobalActions()...)
	}
	return actions
}

func (m *dashboardModel) selectedRow() Row {
	row, _ := m.currentView().table.selectedRow()
	return row
}

// ---- keys ------------------------------------------------------------------

// normalizeKey maps equivalent keys to one name. Terminals that report
// modified keys distinctly (kitty keyboard protocol) send C-[ as "ctrl+[",
// which every view treats as Escape.
func normalizeKey(k string) string {
	if k == "ctrl+[" {
		return "esc"
	}
	return k
}

// Every view closes the same way: esc (or C-[) and ctrl+c close the innermost
// view or prompt, q closes it where q is not text, and ":q" closes it from the
// command line. At the base dashboard, q, ":q" and ctrl+c quit.
func (m dashboardModel) updateKey(key tea.Key) (tea.Model, tea.Cmd) {
	k := normalizeKey(key.String())
	switch {
	case m.command:
		return m.updateCommandKey(k, key.Text)
	case m.overlays.len() > 0:
		return m.updateOverlayKey(k, key.Text)
	case m.filtering:
		return m.updateFilterKey(k, key.Text)
	case m.outputVisible:
		return m.updateOutputKey(k)
	}

	switch k {
	case "q":
		if m.detailOnly {
			m.detailOnly, m.focus = false, dashboardList
			return m, nil
		}
		return m, tea.Quit
	case "ctrl+c":
		if m.detailOnly {
			m.detailOnly, m.focus = false, dashboardList
			return m, nil
		}
		if m.jobs.running() {
			return m, m.jobs.interrupt(m.jobs.last())
		}
		return m, tea.Quit
	case "1", "2", "3", "4":
		return m, m.switchView(m.viewIndex(dashboardPrimaryViews[k[0]-'1']))
	case "R":
		m.views[m.current].table.clearError()
		return m, m.invalidate(m.current)
	case ":":
		m.command, m.cmdline = true, commandLine{history: m.cmdline.history}
		m.refreshCandidates()
		return m, nil
	case "?":
		m.overlays.push(newHelp(m.keys, []KeyScope{ScopeGlobal, ScopeList, ScopePane, ScopeOverlay}, m.currentActions(), m.selectedRow()))
		return m, nil
	case "!":
		if id := m.jobs.last(); id != 0 {
			m.showJob(id)
		}
		return m, nil
	case "/":
		m.filtering, m.focus = true, dashboardList
		return m, nil
	case "esc":
		if m.detailOnly {
			m.detailOnly, m.focus = false, dashboardList
		} else if m.filter != "" {
			m.filter = ""
			m.currentView().table.setFilter("")
			return m, m.scheduleDetail()
		}
		return m, nil
	case "tab", "l", "right":
		m.cycleFocus(1)
		return m, nil
	case "shift+tab", "h", "left":
		m.cycleFocus(-1)
		return m, nil
	case "i":
		m.focus = dashboardInspector
		m.detailOnly = layoutFor(m.width, m.height).DetailOnly
		return m, nil
	case "a":
		m.overlays.push(newActionPalette(m.currentActions(), m.selectedRow()))
		return m, nil
	case "enter":
		return m.primaryAction()
	}

	if m.focus == dashboardNavigation {
		switch k {
		case "j", "down":
			return m, m.switchView(min(len(m.views)-1, m.current+1))
		case "k", "up":
			return m, m.switchView(max(0, m.current-1))
		}
	}
	if m.focus == dashboardInspector {
		area := m.inspectorArea()
		switch k {
		case "j", "down":
			m.inspector.scroll(1, area.Width, area.Height)
		case "k", "up":
			m.inspector.scroll(-1, area.Width, area.Height)
		case "g":
			m.inspector.top()
		case "G":
			m.inspector.bottom()
		case "ctrl+d":
			m.inspector.page(1, area.Width, area.Height)
		case "ctrl+u":
			m.inspector.page(-1, area.Width, area.Height)
		}
		return m, nil
	}

	table := m.currentView().table
	switch k {
	case "j", "down":
		table.move(1)
		return m, m.scheduleDetail()
	case "k", "up":
		table.move(-1)
		return m, m.scheduleDetail()
	case "g":
		table.top()
		return m, m.scheduleDetail()
	case "G":
		table.bottom()
		return m, m.scheduleDetail()
	case "ctrl+d":
		table.page(max(1, m.listArea().Height/2))
		return m, m.scheduleDetail()
	case "ctrl+u":
		table.move(-max(1, m.listArea().Height/2))
		return m, m.scheduleDetail()
	}
	for _, action := range m.currentActions() {
		if action.Key == k {
			return m.startAction(action, m.selectedRow(), nil, false)
		}
	}
	return m, nil
}

func (m *dashboardModel) cycleFocus(delta int) {
	panes := []dashboardFocus{dashboardList, dashboardInspector}
	if layoutFor(m.width, m.height).Wide {
		panes = []dashboardFocus{dashboardNavigation, dashboardList, dashboardInspector}
	}
	at := 0
	for i, pane := range panes {
		if pane == m.focus {
			at = i
		}
	}
	m.focus = panes[(at+delta+len(panes))%len(panes)]
	m.detailOnly = layoutFor(m.width, m.height).DetailOnly && m.focus == dashboardInspector
}

func (m dashboardModel) primaryAction() (tea.Model, tea.Cmd) {
	row, ok := m.currentView().table.selectedRow()
	if !ok {
		return m, nil
	}
	id := ""
	if primary, ok := m.currentView().resource.(PrimaryActionResource); ok {
		id = primary.PrimaryAction(row)
	}
	for _, action := range m.currentActions() {
		if (id != "" && action.ID == id) || (id == "" && action.Primary && action.Available(row).Enabled) {
			return m.startAction(action, row, nil, false)
		}
	}
	m.focus = dashboardInspector
	m.detailOnly = layoutFor(m.width, m.height).DetailOnly
	return m, nil
}

func (m dashboardModel) updateFilterKey(k, text string) (tea.Model, tea.Cmd) {
	switch k {
	case "esc", "ctrl+c":
		m.filtering, m.filter = false, ""
	case "enter":
		m.filtering = false
		return m, nil
	case "backspace":
		m.filter = dropLastRune(m.filter)
	default:
		if text == "" {
			return m, nil
		}
		m.filter += text
	}
	m.currentView().table.setFilter(m.filter)
	return m, m.scheduleDetail()
}

func (m dashboardModel) updateOutputKey(k string) (tea.Model, tea.Cmd) {
	area := m.bodyArea()
	switch k {
	case "esc", "q":
		m.outputVisible = false
	case "ctrl+c":
		if m.jobs.isRunning(m.outputJob) {
			return m, m.jobs.interrupt(m.outputJob)
		}
		m.outputVisible = false
	case ":":
		m.command, m.cmdline = true, commandLine{history: m.cmdline.history}
		m.refreshCandidates()
	case "j", "down":
		m.output.scroll(1, area.Width, area.Height)
	case "k", "up":
		m.output.scroll(-1, area.Width, area.Height)
	case "g":
		m.output.top()
	case "G":
		m.output.bottom()
	case "f":
		m.output.setFollow(true)
	}
	return m, nil
}

func dropLastRune(s string) string {
	if s == "" {
		return s
	}
	_, size := utf8.DecodeLastRuneInString(s)
	return s[:len(s)-size]
}

// ---- overlays ----------------------------------------------------------------

func (m dashboardModel) updateOverlayKey(k, text string) (tea.Model, tea.Cmd) {
	switch top := m.overlays.top().(type) {
	case *helpModel:
		switch k {
		case "esc", "ctrl+c", "q", "?":
			m.overlays.pop()
		case ":":
			m.command, m.cmdline = true, commandLine{history: m.cmdline.history}
			m.refreshCandidates()
		case "j", "down":
			top.move(1, m.height)
		case "k", "up":
			top.move(-1, m.height)
		}
	case *actionPalette:
		switch k {
		case "esc", "ctrl+c":
			m.overlays.pop()
		case "up", "ctrl+p":
			top.move(-1)
		case "down", "ctrl+n":
			top.move(1)
		case "backspace":
			top.setQuery(dropLastRune(top.query))
		case "enter":
			action, available, ok := top.selectedAction()
			if !ok {
				return m, nil
			}
			if !available.Enabled {
				return m, m.notify(action.Label+": "+available.Reason, "warning")
			}
			m.overlays.pop()
			return m.startAction(action, m.selectedRow(), nil, false)
		default:
			if text != "" {
				top.setQuery(top.query + text)
			}
		}
	case *formModel:
		field := top.fields[top.focused]
		switch k {
		case "esc", "ctrl+c":
			m.overlays.pop()
			m.pending = dashboardPendingAction{}
		case "tab", "down":
			top.focusNext()
		case "shift+tab", "up":
			top.focusPrevious()
		case "backspace":
			if field.Kind == FieldText || field.Kind == "" {
				top.set(field.Name, dropLastRune(top.value(field.Name)))
			}
		case "enter":
			values, err := top.submit()
			if err != nil {
				return m, nil
			}
			m.overlays.pop()
			pending := m.pending
			m.pending = dashboardPendingAction{}
			return m.startAction(pending.action, pending.row, values, false)
		default:
			switch {
			case field.Kind == FieldSelect || field.Kind == FieldBoolean:
				switch k {
				case "left", "h":
					top.cycle(-1)
				case "right", "l", "space":
					top.cycle(1)
				}
			case text != "":
				top.set(field.Name, top.value(field.Name)+text)
			}
		}
	case *confirmModel:
		pending := m.pending
		switch k {
		case "esc", "ctrl+c":
			m.overlays.pop()
			m.pending = dashboardPendingAction{}
			return m, nil
		case "enter":
			if !top.approved() {
				return m, nil
			}
		case "backspace":
			top.setInput(dropLastRune(top.input))
			return m, nil
		default:
			if top.danger == DangerConfirm {
				switch strings.ToLower(text) {
				case "y":
					top.selectYes(true)
				case "n", "q":
					m.overlays.pop()
					m.pending = dashboardPendingAction{}
					return m, nil
				}
			} else if text != "" {
				top.setInput(top.input + text)
			}
			return m, nil
		}
		m.overlays.pop()
		m.pending = dashboardPendingAction{}
		if len(m.pendingRaw) > 0 {
			args := m.pendingRaw
			m.pendingRaw = nil
			return m.runRaw(args)
		}
		return m.startAction(pending.action, pending.row, pending.values, true)
	}
	return m, nil
}

// ---- actions -----------------------------------------------------------------

// startAction runs action for row, first collecting form values and the
// required confirmation. confirmed is true once the confirmation passed.
func (m dashboardModel) startAction(action Action, row Row, values Values, confirmed bool) (tea.Model, tea.Cmd) {
	if available := action.Available(row); !available.Enabled {
		return m, m.notify(action.Label+": "+available.Reason, "warning")
	}
	if len(action.Fields) > 0 && values == nil {
		m.pending = dashboardPendingAction{action: action, row: row}
		form := newForm(action.Fields)
		form.title, form.submitText = action.Title, action.Label
		m.overlays.push(form)
		return m, nil
	}
	danger := action.Danger
	if danger == DangerNone && action.Confirm {
		danger = DangerConfirm
	}
	if danger != DangerNone && !confirmed {
		m.pending = dashboardPendingAction{action: action, row: row, values: values}
		confirm := newConfirmation(action, row)
		confirm.danger = danger
		m.overlays.push(confirm)
		return m, nil
	}
	if action.Interactive != nil && action.Execute == nil && action.Run == nil {
		return m, m.jobs.execProcess(action.Interactive(row))
	}
	target := row.ID
	if target == "" {
		target = m.currentView().resource.Name()
	}
	label := action.Label + " " + target
	if action.OperationLabel != nil {
		label = action.OperationLabel(row, values)
	}
	id := m.operations.start(Operation{Resource: target}, label, true)
	sink := &progressSink{}
	m.operations.progress[id] = sink
	index, ctx, clock := m.current, withProgress(m.ctx, sink), m.clock
	run := func() tea.Msg {
		var result ActionResult
		var err error
		switch {
		case action.Execute != nil:
			result, err = action.Execute(ctx, row, values)
		case action.Run != nil:
			result.Text, err = action.Run(ctx, row)
			result.Refresh = true
		}
		return dashboardActionMsg{index: index, operation: id, action: action, row: row, result: result, err: err, at: clock.Now()}
	}
	return m, tea.Batch(run, m.nextOperationTick())
}

func (m dashboardModel) updateAction(msg dashboardActionMsg) (tea.Model, tea.Cmd) {
	m.now = msg.at
	m.operations.complete(msg.operation, msg.err)
	commands := []tea.Cmd{m.nextOperationTick()}
	if msg.err != nil {
		commands = append(commands, m.notify(msg.action.Label+" failed: "+msg.err.Error(), "error"))
		return m, tea.Batch(commands...)
	}
	result := msg.result
	switch {
	case result.Exec != nil:
		commands = append(commands, m.jobs.execProcess(result.Exec))
	case result.Stream != nil:
		id, cmd, err := m.jobs.startStream(result.Stream)
		if err != nil {
			commands = append(commands, m.notify(err.Error(), "error"))
		} else {
			m.showJob(id)
			m.output.setTitle(msg.action.Label + " " + msg.row.ID)
			commands = append(commands, cmd)
		}
	case strings.TrimSpace(result.Text) != "":
		m.output.setTitle(msg.action.Label + " " + msg.row.ID)
		m.output.setText(result.Text)
		m.output.top()
		m.outputVisible = true
	case result.Quiet:
	default:
		commands = append(commands, m.notify(msg.action.Label+" done", "success"))
	}
	if result.Refresh || result.Exec == nil {
		commands = append(commands, m.invalidate(msg.index))
	}
	return m, tea.Batch(commands...)
}

func (m *dashboardModel) showJob(id int) {
	m.outputJob, m.outputVisible = id, true
	m.output.setTitle(m.jobs.title(id))
	text, _ := m.jobs.output(id)
	m.output.setText(text)
	m.output.setFollow(true)
}

func (m dashboardModel) updateJobs(message tea.Msg) (tea.Model, tea.Cmd) {
	update := m.jobs.update(message)
	commands := []tea.Cmd{update.Next}
	if update.ID != 0 && update.ID == m.outputJob && (update.Changed || update.Finished) {
		text, _ := m.jobs.output(update.ID)
		m.output.setText(text)
	}
	if update.Finished {
		switch {
		case update.ExitCode > 0:
			commands = append(commands, m.notify(fmt.Sprintf("job exited %d — ! shows output", update.ExitCode), "warning"))
		case update.ExitCode < 0:
			commands = append(commands, m.notify("job interrupted — ! shows output", "warning"))
		case update.Err != nil && !errors.Is(update.Err, io.EOF):
			commands = append(commands, m.notify(update.Err.Error(), "error"))
		case !m.outputVisible && update.ID != 0:
			commands = append(commands, m.notify("job finished — ! shows output", "success"))
		}
	}
	if update.Refresh {
		commands = append(commands, m.invalidate(m.current))
	}
	return m, tea.Batch(commands...)
}

// ---- ":" command mode ---------------------------------------------------------

func (m *dashboardModel) refreshCandidates() {
	m.candidates, m.usage = nil, ""
	words, err := promptWords(m.cmdline.input)
	if err != nil {
		return
	}
	if len(words) > 0 && containsFold(m.shell.Groups, words[0]) {
		if m.shell.Complete != nil {
			m.candidates = m.shell.Complete(m.ctx, words[1:])
		}
		if m.shell.Usage != nil {
			m.usage = m.shell.Usage(words[1:])
		}
		return
	}
	for _, candidate := range candidates(m.cmdline.input, m.viewNames()) {
		m.candidates = append(m.candidates, Completion{Value: candidate.Text, Desc: candidate.Desc})
	}
	if len(m.candidates) > 8 {
		m.candidates = m.candidates[:8]
	}
}

func (m dashboardModel) updateCommandKey(k, text string) (tea.Model, tea.Cmd) {
	switch k {
	case "esc", "ctrl+c":
		m.command = false
		return m, nil
	case "up":
		m.cmdline.previous()
	case "down":
		m.cmdline.next()
	case "tab", "shift+tab":
		input, _ := m.cmdline.completer.complete(m.cmdline.input, m.viewNames(), k == "shift+tab")
		m.cmdline.input = input
	case "backspace":
		m.cmdline.setInput(dropLastRune(m.cmdline.input))
	case "enter":
		input := strings.TrimSpace(m.cmdline.input)
		m.command = false
		if input == "" {
			return m, nil
		}
		m.cmdline.addHistory()
		return m.runCommandLine(input)
	default:
		if text == "" {
			return m, nil
		}
		m.cmdline.setInput(m.cmdline.input + text)
	}
	m.refreshCandidates()
	return m, nil
}

func (m dashboardModel) runCommandLine(input string) (tea.Model, tea.Cmd) {
	words, err := splitWords(input)
	if err != nil {
		return m, m.notify(err.Error(), "error")
	}
	if len(words) > 0 && containsFold(m.shell.Groups, words[0]) && !viewWord(m.viewNames(), input) {
		if m.shell.Risk != nil && m.shell.Risk(words) != DangerNone {
			m.pendingRaw = words
			m.overlays.push(&confirmModel{danger: DangerConfirm, target: strings.Join(words, " "), label: "machctl " + strings.Join(words, " ")})
			return m, nil
		}
		return m.runRaw(words)
	}
	result, err := resolve(input, m.viewNames())
	if err != nil {
		return m, m.notify(err.Error(), "error")
	}
	switch result.Builtin {
	case BuiltinQuit:
		switch {
		case m.overlays.len() > 0:
			m.overlays.pop()
			m.pending, m.pendingRaw = dashboardPendingAction{}, nil
			return m, nil
		case m.outputVisible:
			m.outputVisible = false
			return m, nil
		case m.detailOnly:
			m.detailOnly, m.focus = false, dashboardList
			return m, nil
		}
		return m, tea.Quit
	case BuiltinHelp:
		m.overlays.push(newHelp(m.keys, []KeyScope{ScopeGlobal, ScopeList, ScopePane, ScopeOverlay}, m.currentActions(), m.selectedRow()))
		return m, nil
	}
	index := m.viewIndex(result.Canonical)
	if index < 0 {
		return m, m.notify("unknown view "+result.Canonical, "error")
	}
	cmd := m.switchView(index)
	m.filter = result.Filter
	m.views[index].table.setFilter(m.filter)
	return m, tea.Batch(cmd, m.scheduleDetail())
}

func (m dashboardModel) runRaw(args []string) (tea.Model, tea.Cmd) {
	if m.shell.Command == nil {
		return m, m.notify("machctl commands are unavailable here", "error")
	}
	if m.shell.Interactive != nil && m.shell.Interactive(args) {
		return m, m.jobs.execProcess(m.shell.Command(args))
	}
	id, cmd, err := m.jobs.startCommand(args, m.shell.Command(args))
	if err != nil {
		return m, m.notify(err.Error(), "error")
	}
	m.showJob(id)
	return m, cmd
}

// ---- controller events ----------------------------------------------------------

func (m *dashboardModel) scheduleReconnect() tea.Cmd {
	delay := dashboardReconnectDelays[min(m.reconnectAttempt, len(dashboardReconnectDelays)-1)]
	m.reconnectAttempt++
	m.reconnect++
	m.reconcile++
	generation, reconcile := m.reconnect, m.reconcile
	return tea.Batch(
		afterDashboard(m.clock, delay, func(time.Time) tea.Msg { return dashboardReconnectMsg{generation: generation} }),
		afterDashboard(m.clock, dashboardReconcileDelay, func(time.Time) tea.Msg { return dashboardReconcileMsg{generation: reconcile} }),
	)
}

func (m dashboardModel) updateEventOpen(msg dashboardEventOpenMsg) (tea.Model, tea.Cmd) {
	m.now = msg.at
	if msg.err != nil || msg.stream == nil {
		m.eventConnected, m.eventErr = false, msg.err
		return m, m.scheduleReconnect()
	}
	m.eventStream, m.eventConnected, m.eventErr, m.reconnectAttempt = msg.stream, true, nil, 0
	return m, m.receiveEventCommand()
}

func (m dashboardModel) updateEvent(msg dashboardEventMsg) (tea.Model, tea.Cmd) {
	m.now = msg.at
	if msg.err != nil {
		if m.eventStream != nil {
			_ = m.eventStream.Close()
		}
		m.eventStream, m.eventConnected = nil, false
		if !errors.Is(msg.err, io.EOF) {
			m.eventErr = msg.err
		}
		return m, m.scheduleReconnect()
	}
	event := msg.event
	if event.Sequence != 0 && event.Sequence <= m.eventCursor {
		return m, m.receiveEventCommand()
	}
	m.eventCursor = max(m.eventCursor, event.Sequence)
	m.events = append(m.events, event)
	if len(m.events) > dashboardEventLimit {
		m.events = append([]Event(nil), m.events[len(m.events)-dashboardEventLimit:]...)
	}
	commands := []tea.Cmd{m.receiveEventCommand()}
	for i := range m.views {
		switch resource := m.views[i].resource.(type) {
		case *dashboardEventResource:
			resource.SetEvents(m.events)
			rows, _ := resource.List(m.ctx)
			m.views[i].table.setRows(rows)
			if resource.Follow() && i == m.current {
				m.views[i].table.top()
			}
		case RefreshingResource:
			for _, kind := range resource.RefreshPolicy().EventKinds {
				if kind == "*" || strings.HasPrefix(event.Kind, kind) {
					commands = append(commands, m.invalidate(i))
					break
				}
			}
		}
	}
	return m, tea.Batch(commands...)
}

func (m dashboardModel) updateReconcile(msg dashboardReconcileMsg) (tea.Model, tea.Cmd) {
	if msg.generation != m.reconcile || m.eventConnected {
		return m, nil
	}
	m.reconcile++
	generation := m.reconcile
	return m, tea.Batch(m.invalidate(m.current),
		afterDashboard(m.clock, dashboardReconcileDelay, func(time.Time) tea.Msg { return dashboardReconcileMsg{generation: generation} }))
}

// ---- rendering ----------------------------------------------------------------

func (m *dashboardModel) bodyArea() rect {
	l := layoutFor(m.width, m.height)
	return rect{Y: 1, Width: m.width, Height: max(0, l.Status.Y-1)}
}

func (m *dashboardModel) listArea() rect { return layoutFor(m.width, m.height).List }

func (m *dashboardModel) inspectorArea() rect { return layoutFor(m.width, m.height).Inspector }

func (m dashboardModel) render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	if m.splash.visible() {
		return centerBlock(m.theme.Accent(m.splash.view())+"\n\n"+m.theme.Dim("Linux VMs for Apple Silicon"), m.width, m.height)
	}
	l := layoutFor(m.width, m.height)
	screen := make([]string, m.height)
	screen[0] = m.renderHeader(m.width)

	body := m.renderBody(l)
	if m.command {
		body = m.overlayCommand(body, l)
	} else if m.overlays.len() > 0 {
		body = overlayBox(body, m.overlays.view(min(m.width-4, 72), max(3, len(body)-2), m.theme), m.width, m.theme)
	}
	for i := 0; i < len(body) && 1+i < m.height; i++ {
		screen[1+i] = body[i]
	}
	if !l.Status.empty() {
		screen[l.Status.Y] = m.renderStatus(m.width)
	}
	if !l.Help.empty() && l.Help.Y != l.Status.Y {
		screen[l.Help.Y] = m.renderHints(m.width)
	}
	for i := range screen {
		screen[i] = padTo(screen[i], m.width)
	}
	return strings.Join(screen, "\n")
}

func (m dashboardModel) renderHeader(width int) string {
	connection := m.theme.StateMarker("running") + " controller"
	if !m.eventConnected && m.eventErr != nil {
		connection = m.theme.StateMarker("error") + " controller"
	}
	left := m.theme.Bold(m.theme.Accent("MACH")) + " " + m.theme.Dim(m.version) + "  " + connection
	if jobs := m.runningJobs(); jobs > 0 {
		left += "  " + m.theme.Pending(fmt.Sprintf("%d job", jobs))
	}
	right := m.theme.Dim(m.now.Format("15:04"))
	return spread(left, right, width)
}

func (m dashboardModel) runningJobs() int {
	if m.jobs.running() {
		return 1
	}
	return 0
}

func (m dashboardModel) renderBody(l layout) []string {
	area := m.bodyArea()
	if m.outputVisible {
		return m.output.render(rect{Width: area.Width, Height: area.Height}, m.theme, true)
	}
	view := m.views[m.current]
	empty := EmptyState{Title: "Nothing here yet"}
	if resource, ok := view.resource.(EmptyResource); ok {
		empty = resource.EmptyState()
		if empty.Art != "" && !showVMEmptyArt(m.theme, m.width, m.height) {
			empty.Art = ""
		}
	}
	title := strings.ToUpper(view.resource.Name())
	if view.loading && len(view.table.filteredRows()) == 0 {
		title += " " + m.theme.Pending(spinnerFrames(m.theme)[int(m.now.UnixMilli()/100)%len(spinnerFrames(m.theme))])
	}
	lines := make([]string, area.Height)

	if l.DetailOnly {
		var pane []string
		if m.detailOnly {
			pane = m.inspector.render(rect{Width: area.Width, Height: area.Height}, m.theme, true)
		} else {
			pane = view.table.renderWithTheme(rect{Width: area.Width, Height: area.Height}, m.theme, title, true, m.now, empty)
		}
		copy(lines, pane)
		return lines
	}

	offset := 0
	if !l.Wide {
		lines[0] = m.renderSwitcher(area.Width)
		offset = 1
	}
	listArea, inspectorArea := l.List, l.Inspector
	listArea.Y, inspectorArea.Y = 0, 0
	if !l.Wide {
		listArea.Height, inspectorArea.Height = area.Height-offset, area.Height-offset
	} else {
		listArea.Height, inspectorArea.Height = area.Height, area.Height
	}
	list := view.table.renderWithTheme(rect{Width: listArea.Width, Height: listArea.Height}, m.theme, title, m.focus == dashboardList, m.now, empty)
	inspector := m.inspector.render(rect{Width: inspectorArea.Width, Height: inspectorArea.Height}, m.theme, m.focus == dashboardInspector)
	var nav []string
	if l.Wide {
		nav = m.renderNavigation(l.Navigation.Width, area.Height)
	}
	separator := m.theme.Dim("│")
	if m.theme.ASCII() {
		separator = "|"
	}
	for i := 0; i < area.Height-offset; i++ {
		var b strings.Builder
		if l.Wide {
			b.WriteString(padTo(at(nav, i), l.Navigation.Width))
			b.WriteString(separator)
		}
		b.WriteString(padTo(at(list, i), listArea.Width))
		b.WriteString(separator)
		b.WriteString(padTo(at(inspector, i), inspectorArea.Width))
		lines[offset+i] = b.String()
	}
	return lines
}

func (m dashboardModel) renderSwitcher(width int) string {
	parts := make([]string, 0, len(dashboardPrimaryViews)+1)
	for i, name := range dashboardPrimaryViews {
		label := fmt.Sprintf("%d %s", i+1, dashboardViewLabel(name))
		if index := m.viewIndex(name); index == m.current {
			parts = append(parts, m.theme.Selected("["+label+"]"))
		} else {
			parts = append(parts, " "+m.theme.Dim(label)+" ")
		}
	}
	if !containsString(dashboardPrimaryViews, m.views[m.current].resource.Name()) {
		parts = append(parts, m.theme.Selected("["+dashboardViewLabel(m.views[m.current].resource.Name())+"]"))
	}
	return spread(strings.Join(parts, " "), m.theme.Dim(": more"), width)
}

func (m dashboardModel) renderNavigation(width, height int) []string {
	groups := []struct {
		title string
		views []string
	}{
		{"Compute", []string{"vm"}},
		{"Network", []string{"network", "dns"}},
		{"Engines", []string{"engine"}},
		{"System", []string{"system", "doctor", "events"}},
	}
	var workloads []string
	for _, view := range m.views {
		name := view.resource.Name()
		if !containsString([]string{"vm", "network", "dns", "engine", "system", "doctor", "events"}, name) {
			workloads = append(workloads, name)
		}
	}
	if len(workloads) > 0 {
		groups = append(groups, struct {
			title string
			views []string
		}{"Workloads", workloads})
	}
	title := " NAVIGATION"
	if m.focus == dashboardNavigation {
		title = m.theme.Selected(title + " ●")
	} else {
		title = m.theme.Dim(title)
	}
	lines := []string{title}
	for _, group := range groups {
		lines = append(lines, " "+m.theme.Dim(group.title))
		for _, name := range group.views {
			index := m.viewIndex(name)
			if index < 0 {
				continue
			}
			label := "   " + dashboardViewLabel(name)
			if index == m.current {
				label = m.theme.Selected(" › " + dashboardViewLabel(name))
			}
			lines = append(lines, label)
		}
	}
	return padRect(lines, width, height)
}

func dashboardViewLabel(name string) string {
	switch name {
	case "vm":
		return "VMs"
	case "network":
		return "Networks"
	case "engine":
		return "Engines"
	case "dns":
		return "DNS"
	case "system":
		return "Status"
	case "doctor":
		return "Doctor"
	case "events":
		return "Events"
	}
	if name == "" {
		return name
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

func (m dashboardModel) renderStatus(width int) string {
	if m.notification.text != "" {
		text := m.notification.text
		switch m.notification.severity {
		case "error":
			text = m.theme.Error("! " + text + "  esc dismiss")
		case "warning":
			text = m.theme.Pending("~ " + text)
		default:
			text = m.theme.OK("✓ " + text)
		}
		return truncate(text, width)
	}
	if display, ok := m.activeOperation(); ok {
		text := display.Spinner + " " + display.Label
		if display.Bar != "" {
			text = display.Bar + " " + display.Label
		}
		if display.Detail != "" && !display.Done {
			text += "  " + m.theme.Dim(display.Detail)
		}
		text += "  " + m.theme.Dim(formatElapsed(display.Elapsed))
		if display.Done {
			text = m.theme.OK("✓ " + display.Label)
			if display.Err != nil {
				text = m.theme.Error("! " + display.Label + ": " + display.Err.Error())
			}
		}
		return truncate(text, width)
	}
	view := m.views[m.current]
	state := m.theme.OK("READY")
	switch {
	case view.loading:
		state = m.theme.Pending("LOADING")
	case view.table.err != nil:
		state = m.theme.Error("STALE")
	}
	age := formatAge(m.now.Sub(view.lastSuccessful))
	if age != "just now" {
		age += " ago"
	}
	detail := "updated " + age
	if view.lastSuccessful.IsZero() {
		detail = "waiting for controller"
	}
	if m.eventConnected {
		detail += " · live"
	} else if m.eventErr != nil {
		detail += " · events reconnecting"
	}
	if m.filter != "" || m.filtering {
		detail += " · filter: " + m.filter
		if m.filtering {
			detail += "▏"
		}
	}
	return truncate(state+"  "+m.theme.Dim(detail), width)
}

func (m dashboardModel) activeOperation() (operationDisplay, bool) {
	for id := range m.operations.operations {
		if display, ok := m.operations.display(id); ok {
			return display, true
		}
	}
	return operationDisplay{}, false
}

func formatElapsed(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%02d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func (m dashboardModel) renderHints(width int) string {
	var hints []string
	switch {
	case m.command:
		hints = []string{"tab complete", "↑↓ history", "enter run", "esc cancel"}
	case m.overlays.len() > 0:
		switch top := m.overlays.top().(type) {
		case *helpModel:
			hints = []string{"j/k scroll", "q close"}
		case *actionPalette:
			hints = []string{"type search", "↑↓ choose", "enter run", "esc close"}
		case *formModel:
			hints = top.hints()
		case *confirmModel:
			hints = []string{"y confirm", "esc cancel"}
			if top.danger == DangerTypedTarget {
				hints = []string{"type the name", "enter confirm", "esc cancel"}
			}
		}
	case m.filtering:
		hints = []string{"type to filter", "enter keep", "esc clear"}
	case m.outputVisible:
		hints = []string{"j/k scroll", "f follow", "ctrl+c interrupt", "q close"}
	default:
		hints = []string{"j/k move", "enter open", "a actions", "/ filter", ": palette", "? help", "q quit"}
		if key, label := m.createHint(); key != "" {
			hints = append([]string{"j/k move", key + " " + label}, hints[1:]...)
		}
		if m.focus == dashboardInspector {
			hints = []string{"j/k scroll", "tab focus", "a actions", "? help", "q quit"}
		}
	}
	parts := make([]string, len(hints))
	for i, hint := range hints {
		key, label, _ := strings.Cut(hint, " ")
		parts[i] = m.theme.Accent(key) + " " + m.theme.Dim(label)
	}
	return truncate(strings.Join(parts, "  "), width)
}

func (m dashboardModel) overlayCommand(body []string, l layout) []string {
	lines := []string{m.theme.Accent(":") + m.cmdline.input + "▏"}
	for _, candidate := range m.candidates {
		line := "  " + candidate.Value
		if candidate.Args != "" {
			line += " " + m.theme.Dim(candidate.Args)
		}
		if candidate.Desc != "" {
			line += "  " + m.theme.Dim(candidate.Desc)
		}
		lines = append(lines, line)
	}
	if m.usage != "" {
		lines = append(lines, m.theme.Dim("usage: "+m.usage))
	}
	start := max(0, len(body)-len(lines))
	for i, line := range lines {
		if start+i < len(body) {
			body[start+i] = truncate(line, m.width)
		}
	}
	return body
}

// ---- layout helpers -----------------------------------------------------------

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}

func padTo(s string, width int) string {
	s = truncate(s, width)
	if gap := width - lipgloss.Width(s); gap > 0 {
		s += strings.Repeat(" ", gap)
	}
	return s
}

func spread(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return truncate(left, width)
	}
	return left + strings.Repeat(" ", gap) + right
}

func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func centerBlock(block string, width, height int) string {
	lines := strings.Split(block, "\n")
	blockWidth := 0
	for _, line := range lines {
		blockWidth = max(blockWidth, lipgloss.Width(line))
	}
	left := max(0, (width-blockWidth)/2)
	top := max(0, (height-len(lines))/2)
	out := make([]string, height)
	for i := range out {
		if j := i - top; j >= 0 && j < len(lines) {
			out[i] = padTo(strings.Repeat(" ", left)+lines[j], width)
		} else {
			out[i] = strings.Repeat(" ", width)
		}
	}
	return strings.Join(out, "\n")
}

// overlayBox draws content in a bordered box centered over body.
func overlayBox(body []string, content string, width int, theme Theme) []string {
	inner := strings.Split(content, "\n")
	boxWidth := 0
	for _, line := range inner {
		boxWidth = max(boxWidth, lipgloss.Width(line))
	}
	boxWidth = min(boxWidth+4, width)
	h, v, tl, tr, bl, br := "─", "│", "╭", "╮", "╰", "╯"
	if theme.ASCII() {
		h, v, tl, tr, bl, br = "-", "|", "+", "+", "+", "+"
	}
	box := []string{theme.Accent(tl + strings.Repeat(h, max(0, boxWidth-2)) + tr)}
	for _, line := range inner {
		box = append(box, theme.Accent(v)+" "+padTo(line, max(0, boxWidth-4))+" "+theme.Accent(v))
	}
	box = append(box, theme.Accent(bl+strings.Repeat(h, max(0, boxWidth-2))+br))
	top := max(0, (len(body)-len(box))/2)
	left := max(0, (width-boxWidth)/2)
	for i, line := range box {
		if top+i >= len(body) {
			break
		}
		body[top+i] = padTo(strings.Repeat(" ", left)+line, width)
	}
	return body
}

// createHint is the first row-less action of the current view, such as
// "n create", so the way to add something is always on screen.
func (m dashboardModel) createHint() (key, label string) {
	if global, ok := m.currentView().resource.(GlobalActionResource); ok {
		for _, action := range global.GlobalActions() {
			if action.Key != "" {
				return action.Key, action.Label
			}
		}
	}
	return "", ""
}
