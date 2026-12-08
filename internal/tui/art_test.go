package tui

import (
	"testing"
	"time"
)

func TestArtFramesAndCapabilitySuppression(t *testing.T) {
	if got := splashDots(); len(got) != 3 || got[0] != ".  " || got[2] != "..." {
		t.Fatalf("dots = %#v", got)
	}
	if got := operationBar(); len(got) != 11 || got[0] != "[>.....]" || got[10] != "[<=....]" {
		t.Fatalf("bar = %#v", got)
	}
	plain := NewTheme(Capabilities{Unicode: true, Motion: true})
	if got := spinnerFrames(plain); len(got) != 10 || got[0] != "⠋" {
		t.Fatalf("unicode spinner = %#v", got)
	}
	dumb := NewTheme(Capabilities{Dumb: true})
	if got := spinnerFrames(dumb); len(got) != 4 || got[0] != "|" {
		t.Fatalf("ASCII spinner = %#v", got)
	}
	reduced := NewTheme(Capabilities{})
	if got := spinnerFrames(reduced); len(got) != 1 || got[0] != "*" {
		t.Fatalf("reduced spinner = %#v", got)
	}
	if showSplash(dumb, 144, 32) || showVMEmptyArt(dumb, 144, 32) || showSplash(plain, 63, 20) {
		t.Fatal("suppressed art was enabled")
	}
}

func TestSplashDismissesAt650MillisecondsWithManualClock(t *testing.T) {
	clock := NewManualClock(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	splash := newSplash(clock, NewTheme(Capabilities{Unicode: true, Motion: true}), 80, 24)
	if !splash.visible() || splash.view() == "" {
		t.Fatal("splash did not start")
	}
	tick := splash.nextTick()
	clock.Advance(180 * time.Millisecond)
	splash.update(<-tick)
	tick = splash.nextTick()
	clock.Advance(180 * time.Millisecond)
	splash.update(<-tick)
	tick = splash.nextTick()
	clock.Advance(180 * time.Millisecond)
	splash.update(<-tick)
	tick = splash.nextTick()
	clock.Advance(110 * time.Millisecond)
	splash.update(<-tick)
	if splash.visible() {
		t.Fatal("splash remained visible after 650ms")
	}
}
