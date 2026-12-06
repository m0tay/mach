package guest

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

func TestChunkWriterWritesInOrder(t *testing.T) {
	var output bytes.Buffer
	writer := newChunkWriter(&output, 4)
	for _, chunk := range [][]byte{[]byte("one"), []byte("two"), []byte("three")} {
		if err := writer.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "onetwothree"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestChunkWriterPropagatesWriteError(t *testing.T) {
	want := errors.New("disk full")
	writer := newChunkWriter(errorWriter{want}, 4)
	if err := writer.Write([]byte("chunk")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); !errors.Is(err, want) {
		t.Errorf("Close() error = %v, want %v", err, want)
	}
}

func TestChunkWriterCancelWaitsForWriter(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	output := &blockingWriter{started: started, release: release}
	writer := newChunkWriter(output, 4)
	if err := writer.Write([]byte("first")); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := writer.Write([]byte("second")); err != nil {
		t.Fatal(err)
	}
	returned := make(chan error, 1)
	go func() { returned <- writer.Cancel() }()
	select {
	case err := <-returned:
		t.Fatalf("Cancel() returned before the active write completed: %v", err)
	case <-time.After(10 * time.Millisecond):
	}
	close(release)
	if err := <-returned; err != nil {
		t.Fatal(err)
	}
	if got, want := output.writes, 1; got != want {
		t.Errorf("writes = %d, want %d", got, want)
	}
}

type errorWriter struct{ err error }

func (w errorWriter) Write([]byte) (int, error) { return 0, w.err }

type blockingWriter struct {
	started chan<- struct{}
	release <-chan struct{}
	once    sync.Once
	writes  int
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	w.writes++
	<-w.release
	return len(p), nil
}

var _ io.Writer = errorWriter{}
