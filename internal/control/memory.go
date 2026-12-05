package control

import (
	"context"
	"runtime/debug"
	"runtime/metrics"
	"time"
)

const (
	memoryReleaseInterval = 30 * time.Second
	// memoryReleaseSlack is how much retained-but-unused heap is tolerated
	// before it is handed back to the OS.
	memoryReleaseSlack = 8 << 20
)

// tuneMemory releases burst memory to the OS once the controller stops using
// it. The Go scavenger returns memory only gradually, which kept RSS high long
// after transfers ended. No soft memory limit is set: under transfer load it
// would make the collector run continuously. GOMEMLIMIT still applies.
func tuneMemory(ctx context.Context) {
	go releaseIdleMemory(ctx, memoryReleaseInterval)
}

func releaseIdleMemory(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sample := []metrics.Sample{{Name: "/memory/classes/heap/free:bytes"}}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			metrics.Read(sample)
			if sample[0].Value.Kind() == metrics.KindUint64 && sample[0].Value.Uint64() > memoryReleaseSlack {
				debug.FreeOSMemory()
			}
		}
	}
}
