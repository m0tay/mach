package control

import (
	"context"
	"sync"
	"time"

	"github.com/m0tay/mach/internal/logx"
)

var (
	metadataLockDebugAfter = time.Second
	metadataLockWarnAfter  = 5 * time.Second
	metadataHeldWarnAfter  = 5 * time.Second
)

func (s *server) lockMetadata(ctx context.Context, op string) func() {
	started := time.Now()
	s.metadataMu.Lock()
	wait := time.Since(started)
	if wait > metadataLockWarnAfter {
		logx.From(ctx).Warn("metadata lock wait", "op", op, "wait_ms", logx.Ms(wait))
	} else if wait > metadataLockDebugAfter {
		logx.From(ctx).Debug("metadata lock wait", "op", op, "wait_ms", logx.Ms(wait))
	}
	held := time.Now()
	var once sync.Once
	timer := time.AfterFunc(metadataHeldWarnAfter, func() {
		once.Do(func() {
			logx.From(ctx).Warn("metadata lock held", "op", op, "held_ms", logx.Ms(time.Since(held)))
		})
	})
	return func() {
		if !timer.Stop() {
			once.Do(func() {})
		}
		s.metadataMu.Unlock()
	}
}

func lifecycleBegin(ctx context.Context, op string, attrs ...any) (time.Time, func(error)) {
	started := time.Now()
	logx.From(ctx).Info(op+" begin", attrs...)
	return started, func(err error) {
		elapsed := time.Since(started)
		if ctx.Err() != nil {
			logx.From(ctx).Warn(op+" canceled by client", "step", "in progress", "elapsed_ms", logx.Ms(elapsed), "error", ctx.Err())
		}
		if err != nil {
			logx.From(ctx).Error(op+" failed", "error", err, "duration_ms", logx.Ms(elapsed))
		} else {
			logx.From(ctx).Info(op+" done", "duration_ms", logx.Ms(elapsed))
		}
	}
}

func lifecycleStep(ctx context.Context, op, name string, started time.Time, attrs ...any) {
	args := []any{"step", name, "duration_ms", logx.Ms(time.Since(started))}
	args = append(args, attrs...)
	logx.From(ctx).Info(op+" step", args...)
}
