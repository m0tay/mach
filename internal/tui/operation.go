package tui

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
)

const operationHold = 1500 * time.Millisecond

// operationModel tracks controller actions independently from the resource
// that initiated them. It deliberately represents only honest phases and
// elapsed time; it never manufactures percentage progress.
type operationModel struct {
	clock      Clock
	theme      Theme
	nextID     int
	operations map[string]*activeOperation
	progress   map[string]*progressSink
}

type activeOperation struct {
	id, resource, label, phase string
	started, completed         time.Time
	err                        error
	long                       bool
	frame                      int
}

type operationTickMsg struct{ at time.Time }

// operationDisplay is the root-facing state for a status line or a row.
type operationDisplay struct {
	ID, Resource, Label, Phase, Spinner, Bar, Detail string
	Elapsed                                          time.Duration
	Done                                             bool
	Err                                              error
}

func newOperationModel(clock Clock, theme Theme) operationModel {
	if clock == nil {
		clock = RealClock{}
	}
	return operationModel{clock: clock, theme: theme, operations: make(map[string]*activeOperation), progress: make(map[string]*progressSink)}
}

// start records an optimistic queued operation. A controller Operation ID is
// preferred, while an empty ID receives a local stable ID for immediate UI.
func (m *operationModel) start(op Operation, label string, long bool) string {
	m.nextID++
	id := op.ID
	if id == "" {
		id = fmt.Sprintf("local-%d", m.nextID)
	}
	phase := op.State
	if phase == "" {
		phase = "queued"
	}
	m.operations[id] = &activeOperation{
		id: id, resource: op.Resource, label: label, phase: phase, started: m.clock.Now(), long: long,
	}
	return id
}

// phase accepts controller event refinement only while the operation is live.
func (m *operationModel) phase(id, phase string) bool {
	op := m.operations[id]
	if op == nil || !op.completed.IsZero() || phase == "" {
		return false
	}
	op.phase = phase
	return true
}

func (m *operationModel) complete(id string, err error) bool {
	op := m.operations[id]
	if op == nil || !op.completed.IsZero() {
		return false
	}
	op.completed, op.err = m.clock.Now(), err
	if err != nil {
		op.phase = "error"
	} else if op.phase == "queued" || op.phase == "starting" {
		op.phase = "ready"
	}
	return true
}

// nextTick schedules only meaningful animation or completion-expiry work.
// It returns nil on a genuinely idle dashboard.
func (m operationModel) nextTick() tea.Cmd {
	delay, ok := m.nextDelay()
	if !ok {
		return nil
	}
	ch := m.clock.After(delay)
	return func() tea.Msg {
		at := <-ch
		return operationTickMsg{at: at}
	}
}

func (m operationModel) nextDelay() (time.Duration, bool) {
	now := m.clock.Now()
	var expiry time.Duration
	for _, op := range m.operations {
		if op.completed.IsZero() {
			if op.long {
				return 120 * time.Millisecond, true
			}
			return 100 * time.Millisecond, true
		}
		remaining := operationHold - now.Sub(op.completed)
		if remaining < 0 {
			remaining = 0
		}
		if expiry == 0 || remaining < expiry {
			expiry = remaining
		}
	}
	return expiry, expiry != 0 || len(m.operations) > 0
}

func (m *operationModel) update(msg tea.Msg) bool {
	tick, ok := msg.(operationTickMsg)
	if !ok {
		return false
	}
	changed := false
	for id, op := range m.operations {
		if !op.completed.IsZero() {
			if !tick.at.Before(op.completed.Add(operationHold)) {
				delete(m.operations, id)
				delete(m.progress, id)
				changed = true
			}
			continue
		}
		op.frame++
		changed = true
	}
	return changed
}

func (m operationModel) display(id string) (operationDisplay, bool) {
	op := m.operations[id]
	if op == nil {
		return operationDisplay{}, false
	}
	display := operationDisplay{
		Detail: m.progress[id].get(),
		ID:     id, Resource: op.resource, Label: op.label, Phase: op.phase,
		Elapsed: m.clock.Now().Sub(op.started), Done: !op.completed.IsZero(), Err: op.err,
	}
	if display.Done {
		if display.Err != nil {
			display.Spinner = "!"
		} else {
			display.Spinner = "✓"
		}
		return display, true
	}
	spinners := spinnerFrames(m.theme)
	display.Spinner = spinners[op.frame%len(spinners)]
	if op.long {
		bars := operationBars(m.theme)
		display.Bar = bars[op.frame%len(bars)]
	}
	return display, true
}

func (m operationModel) active() bool {
	for _, op := range m.operations {
		if op.completed.IsZero() {
			return true
		}
	}
	return false
}
