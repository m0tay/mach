package tui

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// dashFake is a scriptable DashboardBackend. Every call returns immediately;
// the event stream blocks only until the test pushes an event or closes it.
type dashFake struct {
	contractBackend
	mu        sync.Mutex
	machines  []Machine
	listErr   error
	getErr    error
	networks  NetworkList
	engines   []Engine
	watchErr  error
	streams   []*dashEvents
	calls     []string
	actionErr error
	logs      TextStream
	// defaultProblem is returned by DefaultMachineProblem.
	defaultProblem string
	// create scripts CreateDefaults and CreateMachineWithProgress.
	create createScript
}

func (f *dashFake) SetDefaultMachine(_ context.Context, name string) (Machine, error) {
	f.record("default " + name)
	return Machine{Name: name, Default: true}, f.actionErr
}

func (f *dashFake) DefaultMachineProblem(context.Context) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.defaultProblem
}

func (f *dashFake) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *dashFake) called(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == call {
			return true
		}
	}
	return false
}

func (f *dashFake) ListMachines(context.Context, MachineListRequest) ([]Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Machine(nil), f.machines...), f.listErr
}

func (f *dashFake) GetMachine(_ context.Context, name string) (Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return Machine{}, f.getErr
	}
	for _, m := range f.machines {
		if m.Name == name {
			return m, nil
		}
	}
	return Machine{}, errors.New("not found")
}

func (f *dashFake) StartMachine(_ context.Context, name string) (Operation, error) {
	f.record("start " + name)
	return Operation{ID: "op1"}, f.actionErr
}

func (f *dashFake) DeleteMachine(_ context.Context, r DeleteMachineRequest) (Operation, error) {
	f.record("delete " + r.Name)
	return Operation{}, f.actionErr
}

func (f *dashFake) CloneMachine(_ context.Context, r CloneMachineRequest) (Operation, error) {
	f.record("clone " + r.Source + " " + r.Name)
	return Operation{}, f.actionErr
}

func (f *dashFake) MachineLogs(context.Context, MachineLogRequest) (TextStream, error) {
	f.record("logs")
	return f.logs, f.actionErr
}

func (f *dashFake) ShellCommand(name string) *exec.Cmd { return exec.Command("true", name) }

func (f *dashFake) ListNetworks(context.Context) (NetworkList, error) { return f.networks, nil }
func (f *dashFake) ListEngines(context.Context) ([]Engine, error)     { return f.engines, nil }

func (f *dashFake) WatchEvents(context.Context, uint64) (EventStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.watchErr != nil {
		return nil, f.watchErr
	}
	s := &dashEvents{ch: make(chan Event, 16), done: make(chan struct{})}
	f.streams = append(f.streams, s)
	return s, nil
}

func (f *dashFake) stream(i int) *dashEvents {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streams[i]
}

type dashEvents struct {
	ch   chan Event
	done chan struct{}
	once sync.Once
	err  error
}

func (s *dashEvents) Recv() (Event, error) {
	select {
	case e := <-s.ch:
		return e, nil
	case <-s.done:
		if s.err != nil {
			return Event{}, s.err
		}
		return Event{}, io.EOF
	}
}

func (s *dashEvents) Close() error { s.once.Do(func() { close(s.done) }); return nil }

func (s *dashEvents) fail(err error) { s.err = err; s.Close() }

type dashText struct {
	chunks []string
	closed bool
}

func (s *dashText) Recv() (string, error) {
	if len(s.chunks) == 0 {
		return "", io.EOF
	}
	c := s.chunks[0]
	s.chunks = s.chunks[1:]
	return c, nil
}
func (s *dashText) Close() error { s.closed = true; return nil }

var dashEpoch = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func defaultDashFake() *dashFake {
	return &dashFake{
		machines: []Machine{
			{Name: "debian", State: "running", Distro: "debian", Architecture: "aarch64", CPUs: 2, MemoryMiB: 2048, DiskGiB: 20, Default: true, IP: "192.168.64.2"},
			{Name: "nabo", State: "stopped", Distro: "ubuntu", CPUs: 4, MemoryMiB: 4096, DiskGiB: 40},
		},
		networks: NetworkList{Networks: []Network{{Name: "dev", Mode: "shared", CIDR: "192.168.106.0/24", Healthy: true}}},
		engines:  []Engine{{Name: "docker", State: "running", Version: "28.0"}},
	}
}

// dashDriver runs a dashboardModel the way Bubble Tea would, but
// synchronously: commands run on goroutines, their messages are fed back by
// settle, and timer commands stay parked until the manual clock advances.
type dashDriver struct {
	t       *testing.T
	m       dashboardModel
	clock   *ManualClock
	backend *dashFake
	msgs    chan tea.Msg
	quit    bool
	other   []tea.Msg
}

func newDashDriver(t *testing.T, backend *dashFake, opts Options) *dashDriver {
	t.Helper()
	clock := NewManualClock(dashEpoch)
	if opts.Clock == nil {
		opts.Clock = clock
	}
	d := &dashDriver{t: t, clock: clock, backend: backend, msgs: make(chan tea.Msg, 256)}
	d.m = newDashboardModel(t.Context(), backend, "1.0.0", opts)
	d.run(d.m.Init())
	d.settle()
	return d
}

func (d *dashDriver) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() { d.msgs <- cmd() }()
}

func (d *dashDriver) send(msg tea.Msg) {
	d.t.Helper()
	switch x := msg.(type) {
	case nil:
		return
	case tea.BatchMsg:
		for _, cmd := range x {
			d.run(cmd)
		}
		return
	case tea.QuitMsg:
		d.quit = true
		return
	}
	model, cmd := d.m.Update(msg)
	d.m = model.(dashboardModel)
	d.run(cmd)
}

// settle delivers messages until none arrive for a short quiet period.
func (d *dashDriver) settle() {
	d.t.Helper()
	for {
		select {
		case msg := <-d.msgs:
			switch msg.(type) {
			case nil, tea.BatchMsg, tea.QuitMsg, dashboardLoadMsg, dashboardDetailMsg, dashboardDetailDelayMsg,
				dashboardInvalidateMsg, dashboardEventOpenMsg, dashboardEventMsg, dashboardReconnectMsg,
				dashboardReconcileMsg, dashboardSplashMsg, dashboardNotificationMsg, dashboardActionMsg,
				dashboardPollMsg, operationTickMsg, jobsMessage, jobsKillMsg, interactiveDoneMsg:
			default:
				d.other = append(d.other, msg)
			}
			d.send(msg)
		case <-time.After(15 * time.Millisecond):
			return
		}
	}
}

func (d *dashDriver) advance(dur time.Duration) {
	d.t.Helper()
	d.clock.Advance(dur)
	d.settle()
}

func (d *dashDriver) press(keys ...string) {
	d.t.Helper()
	for _, k := range keys {
		d.send(dashKey(k))
		d.settle()
	}
}

func (d *dashDriver) typeText(s string) {
	d.t.Helper()
	for _, r := range s {
		d.press(string(r))
	}
}

func (d *dashDriver) resize(w, h int) {
	d.send(tea.WindowSizeMsg{Width: w, Height: h})
}

func (d *dashDriver) screen() string { return ansi.Strip(d.m.render()) }

func (d *dashDriver) wantScreen(parts ...string) {
	d.t.Helper()
	screen := d.screen()
	for _, p := range parts {
		if !strings.Contains(screen, p) {
			d.t.Fatalf("screen lacks %q:\n%s", p, screen)
		}
	}
}

func (d *dashDriver) rejectScreen(parts ...string) {
	d.t.Helper()
	screen := d.screen()
	for _, p := range parts {
		if strings.Contains(screen, p) {
			d.t.Fatalf("screen unexpectedly has %q:\n%s", p, screen)
		}
	}
}

func dashKey(k string) tea.KeyPressMsg {
	special := map[string]tea.Key{
		"enter":     {Code: tea.KeyEnter},
		"esc":       {Code: tea.KeyEscape},
		"tab":       {Code: tea.KeyTab},
		"shift+tab": {Code: tea.KeyTab, Mod: tea.ModShift},
		"backspace": {Code: tea.KeyBackspace},
		"up":        {Code: tea.KeyUp},
		"down":      {Code: tea.KeyDown},
		"left":      {Code: tea.KeyLeft},
		"right":     {Code: tea.KeyRight},
		"ctrl+c":    {Code: 'c', Mod: tea.ModCtrl},
		"ctrl+[":    {Code: '[', Mod: tea.ModCtrl},
		"ctrl+d":    {Code: 'd', Mod: tea.ModCtrl},
		"ctrl+u":    {Code: 'u', Mod: tea.ModCtrl},
		"ctrl+n":    {Code: 'n', Mod: tea.ModCtrl},
		"ctrl+p":    {Code: 'p', Mod: tea.ModCtrl},
		"space":     {Code: tea.KeySpace, Text: " "},
	}
	if key, ok := special[k]; ok {
		return tea.KeyPressMsg(key)
	}
	r := []rune(k)[0]
	return tea.KeyPressMsg(tea.Key{Code: r, Text: k})
}

func plainTheme() Theme { return NewTheme(Capabilities{Unicode: true}) }

type contextT = context.Context

// scriptedResource is a minimal workload view with caller-supplied actions.
type scriptedResource struct {
	name    string
	rows    []Row
	actions []Action
}

func (r *scriptedResource) Name() string      { return r.name }
func (r *scriptedResource) Aliases() []string { return nil }
func (r *scriptedResource) Columns() []Column { return []Column{{Title: "NAME", Width: 12}} }
func (r *scriptedResource) List(context.Context) ([]Row, error) {
	return r.rows, nil
}
func (r *scriptedResource) Actions() []Action { return r.actions }
func (r *scriptedResource) Describe(_ context.Context, row Row) (string, error) {
	return "id: " + row.ID, nil
}
