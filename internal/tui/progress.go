package tui

import (
	"context"
	"fmt"
	"sync"
)

// progressSink holds the latest progress text of one running operation. The
// action goroutine writes it and the render path reads it, so it is locked;
// the existing operation tick repaints it, which keeps updates flicker-free.
type progressSink struct {
	mu   sync.Mutex
	text string
}

func (s *progressSink) set(text string) {
	s.mu.Lock()
	s.text = text
	s.mu.Unlock()
}

func (s *progressSink) get() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text
}

type progressKey struct{}

func withProgress(ctx context.Context, sink *progressSink) context.Context {
	return context.WithValue(ctx, progressKey{}, sink)
}

// reportProgress lets an action describe what it is doing now. It is a no-op
// outside a dashboard operation.
func reportProgress(ctx context.Context, p CreateProgress) {
	if sink, ok := ctx.Value(progressKey{}).(*progressSink); ok {
		sink.set(formatProgress(p))
	}
}

func formatProgress(p CreateProgress) string {
	if p.BytesDone == 0 {
		return p.Phase
	}
	text := p.Phase + "  " + formatBytes(p.BytesDone)
	if p.BytesPerSecond > 0 {
		text += " · " + formatBytes(p.BytesPerSecond) + "/s"
	}
	return text
}

func formatBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n), "KMGTPE"
	i := -1
	for value >= unit && i < len(suffix)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %ciB", value, suffix[i])
}
