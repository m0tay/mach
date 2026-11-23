package worker

import (
	"errors"
	"testing"
)

func TestFinishAgentWait(t *testing.T) {
	mismatch := errors.Join(errors.New("health"), errUnexpectedAgentIdentity)
	for _, test := range []struct {
		name          string
		err           error
		retryMismatch bool
		want          bool
	}{
		{name: "healthy", want: true},
		{name: "prepared mismatch", err: mismatch, want: true},
		{name: "managed clone mismatch", err: mismatch, retryMismatch: true},
		{name: "transient failure", err: errors.New("unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := finishAgentWait(test.err, test.retryMismatch); got != test.want {
				t.Fatalf("finishAgentWait() = %v, want %v", got, test.want)
			}
		})
	}
}
