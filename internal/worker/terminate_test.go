package worker

import (
	"context"
	"syscall"
	"testing"
	"time"
)

func TestTerminationSignalsExitWedgedWorker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		grace  time.Duration
		second bool
	}{
		{name: "grace elapses", grace: 50 * time.Millisecond},
		{name: "second signal", grace: time.Hour, second: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exited := make(chan int, 1)
			ctx, stop := withTerminationSignals(context.Background(), tc.grace, func(code int) { exited <- code })
			defer stop()
			if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("first SIGTERM did not cancel the worker context")
			}
			if tc.second {
				if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case code := <-exited:
				if code != TerminationExitCode {
					t.Fatalf("exit code = %d", code)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("wedged worker did not exit after termination")
			}
		})
	}
}

func TestTerminationSignalsStopDisarmsExit(t *testing.T) {
	exited := make(chan int, 1)
	_, stop := withTerminationSignals(context.Background(), 20*time.Millisecond, func(code int) { exited <- code })
	stop()
	stop()
	select {
	case code := <-exited:
		t.Fatalf("stopped handler exited with %d", code)
	case <-time.After(100 * time.Millisecond):
	}
}
