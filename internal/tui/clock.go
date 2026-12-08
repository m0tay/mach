package tui

import (
	"context"
	"sync"
	"time"
)

// Clock is the only source of time for dashboard components.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

// RealClock is the production wall clock.
type RealClock struct{}

// Now returns the current wall-clock time.
func (RealClock) Now() time.Time { return time.Now() }

// After delivers the current wall-clock time after d.
func (RealClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type manualTimer struct {
	at  time.Time
	ch  chan time.Time
	ctx context.Context
}

// ManualClock is an explicitly advanced deterministic clock for tests.
type ManualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*manualTimer
}

// NewManualClock starts a deterministic clock at start.
func NewManualClock(start time.Time) *ManualClock { return &ManualClock{now: start} }

// Now returns the manual time.
func (c *ManualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After registers a timer. Advance delivers timers in registration order when
// their deadlines are reached; it never starts a goroutine.
func (c *ManualClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, &manualTimer{at: c.now.Add(d), ch: ch})
	return ch
}

// AfterContext is a cancellable convenience for components that already own a
// context. A cancelled timer is discarded on the next explicit Advance, so it
// cannot deliver an obsolete tick.
func (c *ManualClock) AfterContext(ctx context.Context, d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, &manualTimer{at: c.now.Add(d), ch: ch, ctx: ctx})
	return ch
}

// Advance moves time by d and makes due timers readable in registration order.
func (c *ManualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	remaining := c.timers[:0]
	for _, timer := range c.timers {
		if timer.ctx != nil && timer.ctx.Err() != nil {
			close(timer.ch)
			continue
		}
		if !timer.at.After(c.now) {
			timer.ch <- timer.at
			close(timer.ch)
			continue
		}
		remaining = append(remaining, timer)
	}
	c.timers = remaining
	c.mu.Unlock()
}
