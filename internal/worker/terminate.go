package worker

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// TerminationGrace bounds how long a worker keeps running after its first
// SIGTERM or SIGINT. It covers the 30 s guest poweroff and 15 s forced VM stop
// in bootSmoke; a worker still alive past it is wedged and exits, which ends
// its Virtualization.framework VM with it.
const TerminationGrace = 48 * time.Second

// TerminationExitCode is the exit status of a worker that had to exit hard.
const TerminationExitCode = 143

// WithTerminationSignals cancels workerContext on the first SIGTERM or SIGINT,
// then exits the process when grace elapses or on a second signal. Unlike
// signal.NotifyContext, a wedged worker therefore never ignores termination.
func WithTerminationSignals(ctx context.Context, grace time.Duration) (workerContext context.Context, stop func()) {
	return withTerminationSignals(ctx, grace, func(code int) { os.Exit(code) })
}

func withTerminationSignals(ctx context.Context, grace time.Duration, exit func(int)) (context.Context, func()) {
	workerContext, cancel := context.WithCancel(ctx)
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	quit := make(chan struct{})
	go func() {
		select {
		case <-quit:
			return
		case received := <-signals:
			cancel()
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-quit:
			case again := <-signals:
				fmt.Fprintf(os.Stderr, "Received %v again while stopping; exiting now\n", again)
				exit(TerminationExitCode)
			case <-timer.C:
				fmt.Fprintf(os.Stderr, "Worker did not stop within %v of %v; exiting now\n", grace, received)
				exit(TerminationExitCode)
			}
		}
	}()
	var once bool
	return workerContext, func() {
		if once {
			return
		}
		once = true
		signal.Stop(signals)
		close(quit)
		cancel()
	}
}
