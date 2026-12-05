package control

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestBootGateHonorsLimitAndFIFOOrder(t *testing.T) {
	gate := newBootGate(2)
	first, _, err := gate.acquire(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := gate.acquire(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	defer second()

	queued := make(chan int, 2)
	started := make(chan struct{}, 2)
	var releases [2]func()
	var wg sync.WaitGroup
	for i := range releases {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			release, _, err := gate.acquire(t.Context(), func(position int) { queued <- position })
			if err != nil {
				t.Errorf("waiter %d: %v", index, err)
				return
			}
			releases[index] = release
			started <- struct{}{}
		}(i)
	}
	if got := <-queued; got != 1 {
		t.Fatalf("first queue position = %d, want 1", got)
	}
	if got := <-queued; got != 2 {
		t.Fatalf("second queue position = %d, want 2", got)
	}
	select {
	case <-started:
		t.Fatal("waiter acquired a slot before release")
	case <-time.After(20 * time.Millisecond):
	}

	first()
	<-started
	select {
	case <-started:
		t.Fatal("more than one queued worker acquired the released slot")
	case <-time.After(20 * time.Millisecond):
	}
	second()
	<-started
	for _, release := range releases {
		if release != nil {
			release()
		}
	}
	wg.Wait()
	if gate.active != 0 {
		t.Fatalf("active slots after release = %d", gate.active)
	}
}

func TestBootGateCanceledWaiterDoesNotLeakSlot(t *testing.T) {
	gate := newBootGate(1)
	hold, _, err := gate.acquire(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	positions := make(chan int, 1)
	done := make(chan error, 1)
	go func() {
		_, _, err := gate.acquire(ctx, func(position int) { positions <- position })
		done <- err
	}()
	if got := <-positions; got != 1 {
		t.Fatalf("queue position = %d, want 1", got)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("canceled waiter acquired a slot")
	}
	hold()
	release, _, err := gate.acquire(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if gate.active != 0 {
		t.Fatalf("active slots after canceled waiter = %d", gate.active)
	}
}
