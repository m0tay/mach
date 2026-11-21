package worker

import (
	"context"
	"fmt"
	"os"
	"strconv"
)

const parentWatchdogEnv = "MACH_PARENT_WATCHDOG_FD"

// WithParentWatchdog cancels workerContext when its controller closes the
// inherited watchdog pipe. Workers invoked directly have no watchdog.
func WithParentWatchdog(ctx context.Context) (workerContext context.Context, stop func(), err error) {
	value := os.Getenv(parentWatchdogEnv)
	if value == "" {
		return ctx, func() {}, nil
	}
	fd, err := strconv.Atoi(value)
	if err != nil || fd < 3 {
		return nil, nil, fmt.Errorf("invalid parent watchdog descriptor %q", value)
	}
	file := os.NewFile(uintptr(fd), "mach-parent-watchdog")
	if file == nil {
		return nil, nil, fmt.Errorf("open parent watchdog descriptor %d", fd)
	}
	workerContext, cancel := context.WithCancel(ctx)
	go func() {
		var buffer [1]byte
		_, _ = file.Read(buffer[:])
		cancel()
	}()
	return workerContext, func() {
		_ = file.Close()
		cancel()
	}, nil
}
