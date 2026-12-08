package tui

import (
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

type jobsScriptedTextStream struct {
	results []scriptedTextResult
	closed  int
}

type scriptedTextResult struct {
	text string
	err  error
}

func (s *jobsScriptedTextStream) Recv() (string, error) {
	if len(s.results) == 0 {
		return "", io.EOF
	}
	result := s.results[0]
	s.results = s.results[1:]
	return result.text, result.err
}

func (s *jobsScriptedTextStream) Close() error {
	s.closed++
	return nil
}

func runJobsCmd(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected lifecycle command")
	}
	return cmd()
}

func TestJobsModelStreamsEOFErrorAndCancel(t *testing.T) {
	t.Run("EOF preserves final text and closes once", func(t *testing.T) {
		stream := &jobsScriptedTextStream{results: []scriptedTextResult{{text: "one\n"}, {text: "two\n", err: io.EOF}}}
		jobs := newJobsModel(NewManualClock(time.Unix(0, 0)))
		id, cmd, err := jobs.startStream(stream)
		if err != nil {
			t.Fatal(err)
		}
		first := jobs.update(runJobsCmd(t, cmd))
		if !first.Changed || first.Finished || first.Next == nil {
			t.Fatalf("first update = %#v", first)
		}
		last := jobs.update(runJobsCmd(t, first.Next))
		if !last.Finished || last.Err != nil || last.Output != "one\ntwo\n" {
			t.Fatalf("EOF update = %#v", last)
		}
		if stream.closed != 1 {
			t.Fatalf("Close calls = %d, want 1", stream.closed)
		}
		if err := jobs.cancelStream(id); err != nil || stream.closed != 1 {
			t.Fatalf("second close = %v, calls %d", err, stream.closed)
		}
	})

	t.Run("error is retained", func(t *testing.T) {
		want := errors.New("controller disconnected")
		stream := &jobsScriptedTextStream{results: []scriptedTextResult{{err: want}}}
		jobs := newJobsModel(NewManualClock(time.Unix(0, 0)))
		_, cmd, err := jobs.startStream(stream)
		if err != nil {
			t.Fatal(err)
		}
		got := jobs.update(runJobsCmd(t, cmd))
		if !got.Finished || !errors.Is(got.Err, want) || stream.closed != 1 {
			t.Fatalf("error update = %#v, closes=%d", got, stream.closed)
		}
	})

	t.Run("explicit cancellation is idempotent", func(t *testing.T) {
		stream := &jobsScriptedTextStream{}
		jobs := newJobsModel(NewManualClock(time.Unix(0, 0)))
		id, _, err := jobs.startStream(stream)
		if err != nil {
			t.Fatal(err)
		}
		if err := jobs.cancelStream(id); err != nil {
			t.Fatal(err)
		}
		if err := jobs.cancelStream(id); err != nil || stream.closed != 1 {
			t.Fatalf("second cancellation = %v, closes=%d", err, stream.closed)
		}
	})
}

func TestJobsModelConcurrentOutputAndCap(t *testing.T) {
	jobs := newJobsModel(NewManualClock(time.Unix(0, 0)))
	first := &backgroundJob{id: 1, running: true, updates: make(chan jobsMessage, 1)}
	second := &backgroundJob{id: 2, running: true, updates: make(chan jobsMessage, 1)}
	jobs.jobs[1], jobs.jobs[2], jobs.lastID = first, second, 2

	update := jobs.update(jobsMessage{id: 1, text: "first"})
	if update.ID != 1 || update.Output != "first" || jobs.last() != 2 {
		t.Fatalf("first job update = %#v, last=%d", update, jobs.last())
	}
	update = jobs.update(jobsMessage{id: 2, text: "second"})
	if update.ID != 2 || update.Output != "second" {
		t.Fatalf("second job update = %#v", update)
	}

	tooMuch := strings.Repeat("x\n", jobOutputLimit+20)
	update = jobs.update(jobsMessage{id: 1, text: tooMuch})
	if got := len(strings.Split(update.Output, "\n")); got > jobOutputLimit {
		t.Fatalf("output has %d lines, want at most %d", got, jobOutputLimit)
	}
	if got := expandJobTabs("1\tx", ""); got != "1       x" {
		t.Fatalf("tab expansion = %q", got)
	}
}

func TestJobsModelCommandMergesOutputAndRetainsExit(t *testing.T) {
	jobs := newJobsModel(NewManualClock(time.Unix(0, 0)))
	id, cmd, err := jobs.startCommand([]string{"test"}, exec.Command("/bin/sh", "-c", "printf out; printf err >&2; exit 3"))
	if err != nil {
		t.Fatal(err)
	}
	for {
		update := jobs.update(runJobsCmd(t, cmd))
		if update.Finished {
			if update.ExitCode != 3 || update.Err == nil || !strings.Contains(update.Output, "out") || !strings.Contains(update.Output, "err") {
				t.Fatalf("finished update = %#v", update)
			}
			if got := jobs.title(id); got != "machctl test · exit 3" {
				t.Fatalf("title = %q", got)
			}
			return
		}
		cmd = update.Next
	}
}

func TestJobsModelInterruptSchedulesOneManualDeadline(t *testing.T) {
	clock := NewManualClock(time.Unix(0, 0))
	jobs := newJobsModel(clock)
	id, next, err := jobs.startCommand([]string{"loop"}, exec.Command("/bin/sh", "-c", "trap '' INT; while :; do :; done"))
	if err != nil {
		t.Fatal(err)
	}
	kill := jobs.interrupt(id)
	if kill == nil {
		t.Fatal("interrupt did not schedule a bounded kill")
	}
	if jobs.interrupt(id) != nil {
		t.Fatal("second interrupt scheduled another kill")
	}
	clock.Advance(jobKillGrace)
	if update := jobs.update(runJobsCmd(t, kill)); update.ID != id {
		t.Fatalf("kill update = %#v", update)
	}
	for {
		update := jobs.update(runJobsCmd(t, next))
		if update.Finished {
			if update.ExitCode == 0 {
				t.Fatalf("killed command reported success: %#v", update)
			}
			return
		}
		next = update.Next
	}
}

func TestJobsModelInteractiveReturnRequestsRefresh(t *testing.T) {
	jobs := newJobsModel(NewManualClock(time.Unix(0, 0)))
	if jobs.execProcess(nil) != nil {
		t.Fatal("nil interactive command returned an exec command")
	}
	want := errors.New("shell failed")
	got := jobs.update(interactiveDoneMsg{err: want})
	if !got.Finished || !got.Refresh || !errors.Is(got.Err, want) {
		t.Fatalf("interactive completion = %#v", got)
	}
}
