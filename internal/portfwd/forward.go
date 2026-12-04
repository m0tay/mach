package portfwd

import (
	"context"
	"net"
	"slices"
	"strconv"
	"sync"
)

const maxActive = 128

// Handler relays one accepted host connection to a guest TCP port. It owns conn and returns when the relay ends.
type Handler func(ctx context.Context, conn net.Conn, port uint16) error

// Forwarder keeps one loopback listener per requested guest port.
type Forwarder struct {
	host   string
	handle Handler
	report func(port uint16, err error)
	ctx    context.Context
	cancel context.CancelFunc
	active chan struct{}
	wg     sync.WaitGroup

	mu        sync.Mutex
	closed    bool
	listeners map[uint16]net.Listener
}

// NewForwarder binds listeners on host (e.g. "127.0.0.1"); report is called (may be nil) with nil after a successful bind and with the error after a failed bind or a handler error.
func NewForwarder(host string, handle Handler, report func(port uint16, err error)) *Forwarder {
	ctx, cancel := context.WithCancel(context.Background())
	return &Forwarder{
		host: host, handle: handle, report: report,
		ctx: ctx, cancel: cancel,
		active:    make(chan struct{}, maxActive),
		listeners: map[uint16]net.Listener{},
	}
}

func (f *Forwarder) notify(port uint16, err error) {
	if f.report != nil {
		f.report(port, err)
	}
}

// Reconcile binds a listener for each new port, closes listeners for ports no longer present, and retries previously failed binds. Safe for concurrent use with Ports and Close.
func (f *Forwarder) Reconcile(ctx context.Context, ports []uint16) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	for port, l := range f.listeners {
		if !slices.Contains(ports, port) {
			delete(f.listeners, port)
			_ = l.Close()
		}
	}
	for _, port := range ports {
		if _, ok := f.listeners[port]; ok {
			continue
		}
		var lc net.ListenConfig
		l, err := lc.Listen(ctx, "tcp", net.JoinHostPort(f.host, strconv.Itoa(int(port))))
		if err != nil {
			f.notify(port, err)
			continue
		}
		f.listeners[port] = l
		f.notify(port, nil)
		f.wg.Go(func() {
			acceptLoop(f.ctx, l, f.active, &f.wg, func(conn net.Conn) {
				if err := f.handle(f.ctx, conn, port); err != nil && f.ctx.Err() == nil {
					f.notify(port, err)
				}
			})
			f.mu.Lock()
			if f.listeners[port] == l {
				delete(f.listeners, port)
			}
			f.mu.Unlock()
		})
	}
}

// Ports returns the currently bound ports, sorted.
func (f *Forwarder) Ports() []uint16 {
	f.mu.Lock()
	defer f.mu.Unlock()
	ports := make([]uint16, 0, len(f.listeners))
	for port := range f.listeners {
		ports = append(ports, port)
	}
	slices.Sort(ports)
	return ports
}

// Close closes every listener and waits for accept loops and active handlers to return. Idempotent.
func (f *Forwarder) Close() {
	f.mu.Lock()
	f.closed = true
	for port, l := range f.listeners {
		delete(f.listeners, port)
		_ = l.Close()
	}
	f.mu.Unlock()
	f.cancel()
	f.wg.Wait()
}

// acceptLoop runs run for each accepted connection, at most cap(active) at a time,
// closing excess connections. Connections are closed when ctx ends.
func acceptLoop(ctx context.Context, l net.Listener, active chan struct{}, wg *sync.WaitGroup, run func(net.Conn)) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		select {
		case active <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		wg.Go(func() {
			defer func() { <-active }()
			defer conn.Close()
			defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
			run(conn)
		})
	}
}
