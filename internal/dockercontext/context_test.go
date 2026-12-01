package dockercontext

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type call struct{ args []string }

type fakeRunner struct {
	responses []struct {
		output string
		err    error
	}
	calls []call
}

func (f *fakeRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, call{args: append([]string(nil), args...)})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(f.responses) == 0 {
		return nil, errors.New("unexpected command")
	}
	response := f.responses[0]
	f.responses = f.responses[1:]
	return []byte(response.output), response.err
}

func response(output string, err error) struct {
	output string
	err    error
} {
	return struct {
		output string
		err    error
	}{output, err}
}

func contextJSON(description, host string) string {
	return `[{"Name":"mach","Metadata":{"Description":"` + description + `"},"Endpoints":{"docker":{"Host":"` + host + `"}}}]`
}

func TestEnsureCreatesOnlyMachContext(t *testing.T) {
	runner := &fakeRunner{responses: []struct {
		output string
		err    error
	}{response("", ErrNotFound), response("created", nil)}}
	if err := Ensure(t.Context(), runner, "/tmp/mach/run/docker.sock"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"context", "inspect", "mach"},
		{"context", "create", "mach", "--description", Description, "--docker", "host=unix:///tmp/mach/run/docker.sock"},
	}
	assertCalls(t, runner, want)
}

func TestEnsureIsIdempotentAndUpdatesOwnedContext(t *testing.T) {
	for _, test := range []struct {
		name string
		host string
		want [][]string
	}{
		{"unchanged", "unix:///tmp/new.sock", [][]string{{"context", "inspect", "mach"}}},
		{"update", "unix:///tmp/old.sock", [][]string{{"context", "inspect", "mach"}, {"context", "update", "mach", "--description", Description, "--docker", "host=unix:///tmp/new.sock"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &fakeRunner{responses: []struct {
				output string
				err    error
			}{response(contextJSON(Description, test.host), nil), response("", nil)}}
			if err := Ensure(t.Context(), runner, "/tmp/new.sock"); err != nil {
				t.Fatal(err)
			}
			assertCalls(t, runner, test.want)
		})
	}
}

func TestForeignContextIsPreserved(t *testing.T) {
	for _, action := range []string{"ensure", "remove"} {
		t.Run(action, func(t *testing.T) {
			runner := &fakeRunner{responses: []struct {
				output string
				err    error
			}{response(contextJSON("someone else", "unix:///foreign.sock"), nil)}}
			var err error
			if action == "ensure" {
				err = Ensure(t.Context(), runner, "/tmp/new.sock")
			} else {
				err = Remove(t.Context(), runner)
			}
			if err == nil || !strings.Contains(err.Error(), "foreign") {
				t.Fatalf("expected foreign-context refusal, got %v", err)
			}
			assertCalls(t, runner, [][]string{{"context", "inspect", "mach"}})
		})
	}
}

func TestRemoveOwnedAndMissingAreIdempotent(t *testing.T) {
	owned := &fakeRunner{responses: []struct {
		output string
		err    error
	}{response(contextJSON(Description, "unix:///tmp/mach.sock"), nil), response("", nil)}}
	if err := Remove(t.Context(), owned); err != nil {
		t.Fatal(err)
	}
	assertCalls(t, owned, [][]string{{"context", "inspect", "mach"}, {"context", "rm", "mach"}})

	missing := &fakeRunner{responses: []struct {
		output string
		err    error
	}{response("", ErrNotFound)}}
	if err := Remove(t.Context(), missing); err != nil {
		t.Fatal(err)
	}
	assertCalls(t, missing, [][]string{{"context", "inspect", "mach"}})
}

func TestSocketValidationPrecedesCommands(t *testing.T) {
	for _, socket := range []string{"", "relative.sock", "/tmp/../outside.sock", "unix:///tmp/docker.sock"} {
		runner := &fakeRunner{}
		if err := Ensure(t.Context(), runner, socket); err == nil {
			t.Errorf("socket %q was accepted", socket)
		}
		if len(runner.calls) != 0 {
			t.Errorf("socket %q executed commands: %v", socket, runner.calls)
		}
	}
}

func TestErrorsAndCancellationStopTheSequence(t *testing.T) {
	sentinel := errors.New("command failed")
	for _, test := range []struct {
		name      string
		responses []struct {
			output string
			err    error
		}
		wantCalls int
	}{
		{"inspect", []struct {
			output string
			err    error
		}{response("", sentinel)}, 1},
		{"create", []struct {
			output string
			err    error
		}{response("", ErrNotFound), response("", sentinel)}, 2},
		{"update", []struct {
			output string
			err    error
		}{response(contextJSON(Description, "unix:///old.sock"), nil), response("", sentinel)}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &fakeRunner{responses: test.responses}
			err := Ensure(t.Context(), runner, "/tmp/new.sock")
			if !errors.Is(err, sentinel) || len(runner.calls) != test.wantCalls {
				t.Fatalf("got error %v and %d calls", err, len(runner.calls))
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner := &fakeRunner{responses: []struct {
		output string
		err    error
	}{response("", nil)}}
	if err := Ensure(ctx, runner, "/tmp/new.sock"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("cancellation executed %d commands", len(runner.calls))
	}
}

func TestRemovePropagatesCommandError(t *testing.T) {
	sentinel := errors.New("remove failed")
	runner := &fakeRunner{responses: []struct {
		output string
		err    error
	}{response(contextJSON(Description, "unix:///tmp/mach.sock"), nil), response("", sentinel)}}
	if err := Remove(t.Context(), runner); !errors.Is(err, sentinel) {
		t.Fatalf("got %v, want remove error", err)
	}
	assertCalls(t, runner, [][]string{{"context", "inspect", "mach"}, {"context", "rm", "mach"}})
}

func TestMalformedInspectNeverMutates(t *testing.T) {
	for _, output := range []string{"", `{}`, `[]`, `[{"Name":"default"}]`} {
		runner := &fakeRunner{responses: []struct {
			output string
			err    error
		}{response(output, nil)}}
		err := Ensure(t.Context(), runner, "/tmp/new.sock")
		if err == nil {
			t.Fatalf("inspect output %q was accepted", output)
		}
		assertCalls(t, runner, [][]string{{"context", "inspect", "mach"}})
	}
}

func assertCalls(t *testing.T, runner *fakeRunner, want [][]string) {
	t.Helper()
	got := make([][]string, len(runner.calls))
	for index := range runner.calls {
		got[index] = runner.calls[index].args
		for _, argument := range got[index] {
			if argument == "use" {
				t.Fatalf("context use was invoked: %v", got)
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %#v, want %#v", got, want)
	}
}
