package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	jobOutputLimit = 5000
	jobKillGrace   = 2 * time.Second
)

// jobsModel owns background command and text-stream lifecycles. It is kept
// independent of application focus and panes: the root decides whether a
// received update should open or update a pane.
type jobsModel struct {
	clock   Clock
	nextID  int
	lastID  int
	jobs    map[int]*backgroundJob
	streams map[int]*streamJob
}

type backgroundJob struct {
	id       int
	args     []string
	cmd      *exec.Cmd
	reader   io.ReadCloser
	output   string
	running  bool
	exitCode int
	err      error
	updates  chan jobsMessage
	done     chan struct{}
	cancel   sync.Once
}

type streamJob struct {
	id      int
	stream  TextStream
	output  string
	running bool
	err     error
	closed  sync.Once
}

type jobsMessage struct {
	id       int
	text     string
	done     bool
	err      error
	exitCode int
	stream   bool
}

type jobsKillMsg struct{ id int }

// interactiveDoneMsg reports the return from tea.ExecProcess. The root uses
// Refresh to reload the selected resource after the alternate screen returns.
type interactiveDoneMsg struct{ err error }

// jobsUpdate describes the effect that a root model may render. It contains no
// focus decision, so an overlay cannot be displaced by background output.
type jobsUpdate struct {
	ID       int
	Changed  bool
	Finished bool
	Output   string
	Err      error
	ExitCode int
	IsStream bool
	Refresh  bool
	Next     tea.Cmd
}

func newJobsModel(clock Clock) jobsModel {
	if clock == nil {
		clock = RealClock{}
	}
	return jobsModel{
		clock:   clock,
		jobs:    make(map[int]*backgroundJob),
		streams: make(map[int]*streamJob),
	}
}

// startCommand begins cmd with stdout and stderr merged. The returned command
// waits only for the next update; it never mutates dashboard focus.
func (m *jobsModel) startCommand(args []string, cmd *exec.Cmd) (int, tea.Cmd, error) {
	if cmd == nil {
		return 0, nil, errors.New("command execution unavailable")
	}
	out, in, err := os.Pipe()
	if err != nil {
		return 0, nil, err
	}
	cmd.Stdout, cmd.Stderr, cmd.Stdin = in, in, strings.NewReader("")
	if err := cmd.Start(); err != nil {
		_ = out.Close()
		_ = in.Close()
		return 0, nil, err
	}
	_ = in.Close()
	m.nextID++
	job := &backgroundJob{
		id:      m.nextID,
		args:    append([]string(nil), args...),
		cmd:     cmd,
		reader:  out,
		running: true,
		updates: make(chan jobsMessage, 16),
		done:    make(chan struct{}),
	}
	m.jobs[job.id], m.lastID = job, job.id
	go readBackgroundJob(job)
	return job.id, readJobUpdate(job), nil
}

func readBackgroundJob(job *backgroundJob) {
	defer job.reader.Close()
	buf := make([]byte, 4096)
	for {
		n, readErr := job.reader.Read(buf)
		if n > 0 {
			job.updates <- jobsMessage{id: job.id, text: string(buf[:n])}
		}
		if readErr == nil {
			continue
		}
		waitErr := job.cmd.Wait()
		exitCode := 0
		if job.cmd.ProcessState != nil {
			exitCode = job.cmd.ProcessState.ExitCode()
		}
		job.updates <- jobsMessage{id: job.id, done: true, err: waitErr, exitCode: exitCode}
		close(job.done)
		return
	}
}

func readJobUpdate(job *backgroundJob) tea.Cmd {
	return func() tea.Msg { return <-job.updates }
}

// startStream starts receiving a controller-owned text stream. Unlike command
// jobs, stream receives are performed by Bubble Tea commands, so cancellation
// has no goroutine to strand.
func (m *jobsModel) startStream(stream TextStream) (int, tea.Cmd, error) {
	if stream == nil {
		return 0, nil, errors.New("stream unavailable")
	}
	m.nextID++
	job := &streamJob{id: m.nextID, stream: stream, running: true}
	m.streams[job.id], m.lastID = job, job.id
	return job.id, readStreamUpdate(job), nil
}

func readStreamUpdate(job *streamJob) tea.Cmd {
	return func() tea.Msg {
		text, err := job.stream.Recv()
		return jobsMessage{id: job.id, text: text, done: err != nil, err: err, stream: true}
	}
}

// update routes one lifecycle message and schedules one subsequent receive
// only while its job remains active.
func (m *jobsModel) update(msg tea.Msg) jobsUpdate {
	switch x := msg.(type) {
	case interactiveDoneMsg:
		return jobsUpdate{Finished: true, Err: x.err, Refresh: true}
	case jobsKillMsg:
		job := m.jobs[x.id]
		if job == nil || !job.running || job.cmd.Process == nil {
			return jobsUpdate{ID: x.id}
		}
		_ = job.reader.Close()
		_ = job.cmd.Process.Kill()
		return jobsUpdate{ID: x.id}
	case jobsMessage:
		if x.stream {
			return m.updateStream(x)
		}
		return m.updateCommand(x)
	default:
		return jobsUpdate{}
	}
}

// execProcess is the single handoff point for interactive shells. Bubble Tea
// restores the alternate screen, then the root receives a refresh request.
func (m jobsModel) execProcess(cmd *exec.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return interactiveDoneMsg{err: err} })
}

func (m *jobsModel) updateCommand(msg jobsMessage) jobsUpdate {
	job := m.jobs[msg.id]
	if job == nil {
		return jobsUpdate{ID: msg.id}
	}
	if msg.text != "" {
		job.output = capOutput(job.output + expandJobTabs(msg.text, job.output))
	}
	update := jobsUpdate{ID: job.id, Changed: msg.text != "", Output: job.output, ExitCode: job.exitCode}
	if !msg.done {
		update.Next = readJobUpdate(job)
		return update
	}
	job.running, job.err, job.exitCode = false, msg.err, msg.exitCode
	if job.exitCode == 0 && job.err != nil {
		job.exitCode = 1
	}
	update.Finished, update.Err, update.ExitCode, update.Output = true, job.err, job.exitCode, job.output
	return update
}

func (m *jobsModel) updateStream(msg jobsMessage) jobsUpdate {
	job := m.streams[msg.id]
	if job == nil {
		return jobsUpdate{ID: msg.id, IsStream: true}
	}
	if msg.text != "" {
		job.output = capOutput(job.output + expandJobTabs(msg.text, job.output))
	}
	update := jobsUpdate{ID: job.id, Changed: msg.text != "", Output: job.output, IsStream: true}
	if !msg.done {
		update.Next = readStreamUpdate(job)
		return update
	}
	job.running = false
	if !errors.Is(msg.err, io.EOF) {
		job.err = msg.err
	}
	m.closeStream(job)
	update.Finished, update.Err = true, job.err
	return update
}

// interrupt asks a command to exit, then schedules one bounded forced kill.
// Calling it repeatedly is safe and never schedules a second grace timer.
func (m *jobsModel) interrupt(id int) tea.Cmd {
	job := m.jobs[id]
	if job == nil || !job.running || job.cmd.Process == nil {
		return nil
	}
	scheduled := false
	job.cancel.Do(func() {
		scheduled = true
		_ = job.cmd.Process.Signal(os.Interrupt)
	})
	if !scheduled {
		return nil
	}
	deadline := m.clock.After(jobKillGrace)
	return func() tea.Msg {
		select {
		case <-job.done:
			return nil
		case <-deadline:
			return jobsKillMsg{id: id}
		}
	}
}

// cancelStream closes a stream exactly once. It is intentionally independent
// of output-pane visibility; closing a pane must not cancel a background job.
func (m *jobsModel) cancelStream(id int) error {
	job := m.streams[id]
	if job == nil {
		return nil
	}
	job.running = false
	return m.closeStream(job)
}

func (m *jobsModel) closeStream(job *streamJob) (err error) {
	job.closed.Do(func() { err = job.stream.Close() })
	return err
}

// isRunning reports whether job id is a command or stream still running.
func (m jobsModel) isRunning(id int) bool {
	if job := m.jobs[id]; job != nil && job.running {
		return true
	}
	if job := m.streams[id]; job != nil && job.running {
		return true
	}
	return false
}

func (m jobsModel) running() bool {
	for _, job := range m.jobs {
		if job.running {
			return true
		}
	}
	for _, job := range m.streams {
		if job.running {
			return true
		}
	}
	return false
}

func (m jobsModel) output(id int) (string, bool) {
	if job := m.jobs[id]; job != nil {
		return job.output, true
	}
	if job := m.streams[id]; job != nil {
		return job.output, true
	}
	return "", false
}

func (m jobsModel) last() int { return m.lastID }

func (m jobsModel) title(id int) string {
	if job := m.jobs[id]; job != nil {
		title := "machctl " + strings.Join(job.args, " ")
		if job.running {
			return title + " · running…"
		}
		return fmt.Sprintf("%s · exit %d", title, job.exitCode)
	}
	return ""
}

func capOutput(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) > jobOutputLimit {
		lines = lines[len(lines)-jobOutputLimit:]
	}
	return strings.Join(lines, "\n")
}

// expandJobTabs keeps captured command and stream output aligned at the same
// eight-column stops as the legacy output pane without coupling jobs to it.
func expandJobTabs(chunk, prior string) string {
	if !strings.Contains(chunk, "\t") {
		return chunk
	}
	column := len([]rune(prior[strings.LastIndex(prior, "\n")+1:]))
	var out strings.Builder
	for _, r := range chunk {
		switch r {
		case '\t':
			spaces := 8 - column%8
			out.WriteString(strings.Repeat(" ", spaces))
			column += spaces
		case '\n':
			out.WriteRune(r)
			column = 0
		default:
			out.WriteRune(r)
			column++
		}
	}
	return out.String()
}
