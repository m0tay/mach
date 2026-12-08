package tui

import (
	"errors"
	"testing"
	"time"
)

func TestOperationModelPhasesAnimationAndExpiry(t *testing.T) {
	clock := NewManualClock(time.Unix(100, 0))
	theme := NewTheme(Capabilities{Color: true, Unicode: true, Motion: true})
	operations := newOperationModel(clock, theme)
	id := operations.start(Operation{ID: "start-alpha", Resource: "alpha"}, "starting alpha", true)
	if got, ok := operations.display(id); !ok || got.Phase != "queued" || got.Spinner != "⠋" || got.Bar != "[>.....]" {
		t.Fatalf("initial display = %#v, exists=%v", got, ok)
	}
	if !operations.phase(id, "starting") {
		t.Fatal("phase update rejected")
	}
	cmd := operations.nextTick()
	if cmd == nil {
		t.Fatal("active operation has no tick")
	}
	clock.Advance(120 * time.Millisecond)
	if !operations.update(cmd()) {
		t.Fatal("tick did not update animation")
	}
	if got, _ := operations.display(id); got.Spinner != "⠙" || got.Bar != "[=>....]" || got.Elapsed != 120*time.Millisecond {
		t.Fatalf("animated display = %#v", got)
	}
	if !operations.complete(id, nil) {
		t.Fatal("completion rejected")
	}
	if got, _ := operations.display(id); !got.Done || got.Spinner != "✓" || got.Phase != "ready" {
		t.Fatalf("completion display = %#v", got)
	}
	cmd = operations.nextTick()
	clock.Advance(operationHold)
	operations.update(cmd())
	if _, ok := operations.display(id); ok {
		t.Fatal("completion display outlived its hold")
	}
	if operations.nextTick() != nil {
		t.Fatal("idle operations scheduled a tick")
	}
}

func TestOperationModelErrorAndReducedMotion(t *testing.T) {
	clock := NewManualClock(time.Unix(0, 0))
	operations := newOperationModel(clock, NewTheme(Capabilities{Unicode: true, Motion: false}))
	id := operations.start(Operation{Resource: "debian"}, "stopping debian", true)
	if got, _ := operations.display(id); got.Spinner != "*" || got.Bar != "[busy..]" {
		t.Fatalf("reduced-motion display = %#v", got)
	}
	want := errors.New("stopped responding")
	if !operations.complete(id, want) {
		t.Fatal("error completion rejected")
	}
	if got, _ := operations.display(id); got.Spinner != "!" || !errors.Is(got.Err, want) || got.Phase != "error" {
		t.Fatalf("error display = %#v", got)
	}
	if operations.phase(id, "ready") {
		t.Fatal("completed operation accepted a later phase")
	}
}
