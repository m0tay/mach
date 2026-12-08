package tui

import (
	"context"
	"testing"
	"time"
)

func TestManualClockOrdersTimers(t *testing.T) {
	start := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	clock := NewManualClock(start)
	later := clock.After(2 * time.Second)
	first := clock.After(time.Second)
	clock.Advance(time.Second)
	if got := <-first; !got.Equal(start.Add(time.Second)) {
		t.Fatalf("first = %s", got)
	}
	select {
	case got := <-later:
		t.Fatalf("late timer fired early: %s", got)
	default:
	}
	clock.Advance(time.Second)
	if got := <-later; !got.Equal(start.Add(2 * time.Second)) {
		t.Fatalf("later = %s", got)
	}
}

func TestManualClockCancellationDoesNotDeliver(t *testing.T) {
	clock := NewManualClock(time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	timer := clock.AfterContext(ctx, time.Second)
	cancel()
	clock.Advance(time.Second)
	if _, ok := <-timer; ok {
		t.Fatal("cancelled timer delivered")
	}
}
