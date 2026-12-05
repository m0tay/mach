package control

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"

	"github.com/m0tay/mach/internal/legacy"
)

var errBootGateClosed = errors.New("boot gate is closed")

func configuredBootConcurrency(config legacy.Config) int {
	limit := int(config.BootConcurrency)
	if limit < minBootConcurrency || limit > maxBootConcurrency {
		limit = defaultBootConcurrency
	}
	if override, err := strconv.Atoi(os.Getenv("MACH_BOOT_CONCURRENCY")); err == nil && override >= minBootConcurrency && override <= maxBootConcurrency {
		limit = override
	}
	return limit
}

const (
	defaultBootConcurrency = 3
	minBootConcurrency     = 1
	maxBootConcurrency     = 16
)

type bootWaiter struct {
	ready   chan struct{}
	granted bool
	closed  bool
}

// bootGate bounds the number of workers between process start and guest-agent
// readiness. Waiters are granted in arrival order, except for canceled waits.
type bootGate struct {
	mu      sync.Mutex
	limit   int
	active  int
	closed  bool
	waiters []*bootWaiter
}

func newBootGate(limit int) *bootGate {
	if limit < minBootConcurrency || limit > maxBootConcurrency {
		limit = defaultBootConcurrency
	}
	return &bootGate{limit: limit}
}

func (g *bootGate) acquire(ctx context.Context, queued func(int)) (func(), int, error) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, 0, errBootGateClosed
	}
	if g.active < g.limit && len(g.waiters) == 0 {
		g.active++
		g.mu.Unlock()
		return g.releaseFunc(), 0, nil
	}
	waiter := &bootWaiter{ready: make(chan struct{})}
	position := len(g.waiters) + 1
	g.waiters = append(g.waiters, waiter)
	g.mu.Unlock()
	if queued != nil {
		queued(position)
	}

	for {
		select {
		case <-waiter.ready:
			if waiter.closed {
				return nil, position, errBootGateClosed
			}
			if err := ctx.Err(); err != nil {
				g.releaseGranted(waiter)
				return nil, position, err
			}
			return g.releaseFunc(), position, nil
		case <-ctx.Done():
			g.mu.Lock()
			granted := waiter.granted
			if !granted {
				for index, candidate := range g.waiters {
					if candidate == waiter {
						g.waiters = append(g.waiters[:index], g.waiters[index+1:]...)
						break
					}
				}
			}
			g.mu.Unlock()
			if granted {
				g.releaseGranted(waiter)
			}
			return nil, position, ctx.Err()
		}
	}
}

func (g *bootGate) releaseFunc() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			g.active--
			g.grantLocked()
			g.mu.Unlock()
		})
	}
}

func (g *bootGate) releaseGranted(waiter *bootWaiter) {
	g.mu.Lock()
	if waiter.granted {
		waiter.granted = false
		g.active--
		g.grantLocked()
	}
	g.mu.Unlock()
}

func (g *bootGate) grantLocked() {
	if g.closed {
		return
	}
	for g.active < g.limit && len(g.waiters) != 0 {
		waiter := g.waiters[0]
		g.waiters = g.waiters[1:]
		waiter.granted = true
		g.active++
		close(waiter.ready)
	}
}

func (g *bootGate) close() {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.closed = true
	for _, waiter := range g.waiters {
		waiter.closed = true
		close(waiter.ready)
	}
	g.waiters = nil
	g.mu.Unlock()
}

func (g *bootGate) setLimit(limit int) {
	if limit < minBootConcurrency || limit > maxBootConcurrency {
		return
	}
	g.mu.Lock()
	g.limit = limit
	g.grantLocked()
	g.mu.Unlock()
}

func (s *server) bootGateFor(config legacy.Config) *bootGate {
	s.bootGateMu.Lock()
	defer s.bootGateMu.Unlock()
	if s.bootGate == nil {
		s.bootGate = newBootGate(configuredBootConcurrency(config))
	}
	return s.bootGate
}
