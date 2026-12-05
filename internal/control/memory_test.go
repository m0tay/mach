package control

import (
	"context"
	"runtime"
	"testing"
	"time"
)

func TestReleaseIdleMemoryStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { releaseIdleMemory(ctx, time.Millisecond); close(done) }()
	buf := make([]byte, 32<<20)
	buf[0] = 1
	buf = nil
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("releaseIdleMemory did not stop")
	}
}
