package networkhelper

import (
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
)

const (
	ethernetHeader = 14
	maxFrame       = 64 * 1024
	endpointQueue  = 64
)

// Iface is the packet-facing side of one vmnet interface.
type Iface interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
}

type framePump struct {
	network         Network
	iface           Iface
	mu              sync.RWMutex
	closed          bool
	endpoints       map[*endpoint]struct{}
	learned         map[[6]byte]*endpoint
	rx, tx, dropped atomic.Uint64
	healthy         atomic.Bool
	done            chan struct{}
	closeOnce       sync.Once
}

type endpoint struct {
	pump      *framePump
	file      *os.File
	mac       [6]byte
	detach    func()
	out       chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func newFramePump(n Network, iface Iface) *framePump {
	p := &framePump{network: n, iface: iface, endpoints: make(map[*endpoint]struct{}), learned: make(map[[6]byte]*endpoint), done: make(chan struct{})}
	p.healthy.Store(true)
	go p.readIface()
	return p
}

func (p *framePump) attach(file *os.File, mac net.HardwareAddr) *endpoint {
	var key [6]byte
	copy(key[:], mac)
	e := &endpoint{pump: p, file: file, mac: key, out: make(chan []byte, endpointQueue), done: make(chan struct{})}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = file.Close()
		return nil
	}
	p.endpoints[e] = struct{}{}
	p.mu.Unlock()
	go e.read()
	go e.write()
	return e
}

func (e *endpoint) read() {
	buf := make([]byte, maxFrame)
	for {
		n, err := e.file.Read(buf)
		if err != nil {
			e.close()
			return
		}
		if n > 0 {
			e.pump.fromEndpoint(e, buf[:n])
		}
	}
}

func (e *endpoint) write() {
	for {
		select {
		case <-e.done:
			return
		case frame := <-e.out:
			if _, err := e.file.Write(frame); err != nil {
				e.close()
				return
			}
		}
	}
}

func (e *endpoint) enqueue(frame []byte) {
	frame = append([]byte(nil), frame...)
	select {
	case <-e.done:
		e.pump.dropped.Add(1)
	case e.out <- frame:
		e.pump.tx.Add(1)
	default:
		e.pump.dropped.Add(1)
	}
}

func (e *endpoint) close() {
	e.closeOnce.Do(func() {
		close(e.done)
		_ = e.file.Close()
		if e.detach != nil {
			e.detach()
		}
		p := e.pump
		p.mu.Lock()
		delete(p.endpoints, e)
		for mac, owner := range p.learned {
			if owner == e {
				delete(p.learned, mac)
			}
		}
		p.mu.Unlock()
	})
}

func (p *framePump) validFrame(frame []byte) bool {
	return len(frame) >= ethernetHeader && len(frame) <= p.network.MTU+ethernetHeader && len(frame) <= maxFrame
}

func (p *framePump) fromEndpoint(src *endpoint, frame []byte) {
	if !p.validFrame(frame) || !macEqual(frame[6:12], src.mac[:]) {
		p.dropped.Add(1)
		return
	}
	p.rx.Add(1)
	var source [6]byte
	copy(source[:], frame[6:12])
	p.mu.Lock()
	p.learned[source] = src
	dest := p.learned[macKey(frame[:6])]
	peers := make([]*endpoint, 0, len(p.endpoints))
	for e := range p.endpoints {
		if e == src {
			continue
		}
		if dest == nil || dest == e || frame[0]&1 != 0 {
			peers = append(peers, e)
		}
	}
	p.mu.Unlock()
	for _, e := range peers {
		e.enqueue(frame)
	}
	if _, err := p.iface.Write(frame); err != nil {
		p.dropped.Add(1)
	} else {
		p.tx.Add(1)
	}
}

func (p *framePump) readIface() {
	buf := make([]byte, maxFrame)
	for {
		n, err := p.iface.Read(buf)
		if err != nil {
			p.healthy.Store(false)
			if !errors.Is(err, io.EOF) {
				p.dropped.Add(1)
			}
			return
		}
		if n == 0 {
			continue
		}
		frame := buf[:n]
		if !p.validFrame(frame) {
			p.dropped.Add(1)
			continue
		}
		p.rx.Add(1)
		p.mu.RLock()
		dest := p.learned[macKey(frame[:6])]
		peers := make([]*endpoint, 0, len(p.endpoints))
		for e := range p.endpoints {
			if dest == nil || dest == e || frame[0]&1 != 0 {
				peers = append(peers, e)
			}
		}
		p.mu.RUnlock()
		for _, e := range peers {
			e.enqueue(frame)
		}
	}
}

func (p *framePump) status() NetworkStatus {
	p.mu.RLock()
	count := len(p.endpoints)
	p.mu.RUnlock()
	n := p.network
	n.Healthy = p.healthy.Load()
	return NetworkStatus{Network: n, Attachments: count, Rx: p.rx.Load(), Tx: p.tx.Load(), Dropped: p.dropped.Load()}
}

func (p *framePump) close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		endpoints := make([]*endpoint, 0, len(p.endpoints))
		for e := range p.endpoints {
			endpoints = append(endpoints, e)
		}
		p.mu.Unlock()
		for _, e := range endpoints {
			e.close()
		}
		_ = p.iface.Close()
		close(p.done)
	})
}

func macKey(b []byte) [6]byte   { var k [6]byte; copy(k[:], b); return k }
func macEqual(a, b []byte) bool { return len(a) == 6 && len(b) == 6 && string(a) == string(b) }
