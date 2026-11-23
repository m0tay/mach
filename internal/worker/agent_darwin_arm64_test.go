package worker

import (
	"errors"
	"os"
	"path/filepath"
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

func TestRecordCloneCapability(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, cloneCapabilityFile)
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if err := recordCloneCapability(directory); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != cloneCapability {
		t.Fatalf("capability = %q, %v", data, err)
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("capability mode: %v, %v", info, err)
	}
}
