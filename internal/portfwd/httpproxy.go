package portfwd

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	maxHead     = 8 << 10
	headTimeout = 5 * time.Second
)

// Proxy routes HTTP connections to guest ports by Host header.
type Proxy struct {
	listener net.Listener
	resolve  func(ctx context.Context, host string) (port uint16, ok bool, err error)
	handle   Handler
	ctx      context.Context
	cancel   context.CancelFunc
}

// ListenProxy binds address. resolve maps an HTTP Host header value to a guest port; ok=false means no route.
func ListenProxy(address string, resolve func(ctx context.Context, host string) (port uint16, ok bool, err error), handle Handler) (*Proxy, error) {
	l, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Proxy{listener: l, resolve: resolve, handle: handle, ctx: ctx, cancel: cancel}, nil
}

func (p *Proxy) Addr() net.Addr { return p.listener.Addr() }

// Serve accepts until ctx ends or Close; returns nil on orderly shutdown and waits for active handlers.
func (p *Proxy) Serve(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	defer p.cancel()
	defer context.AfterFunc(ctx, func() { _ = p.Close() })()
	active := make(chan struct{}, maxActive)
	acceptLoop(p.ctx, p.listener, active, &wg, p.serveConn)
	return nil
}

func (p *Proxy) Close() error {
	p.cancel()
	return p.listener.Close()
}

func (p *Proxy) serveConn(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(headTimeout))
	buf := make([]byte, maxHead)
	n := 0
	for !bytes.Contains(buf[:n], []byte("\r\n\r\n")) {
		if n == len(buf) {
			respond(conn, 431, "Request Header Fields Too Large", "request headers too large")
			return
		}
		m, err := conn.Read(buf[n:])
		n += m
		if err != nil && !bytes.Contains(buf[:n], []byte("\r\n\r\n")) {
			respond(conn, 400, "Bad Request", "incomplete request")
			return
		}
	}
	host, ok := parseHost(buf[:n])
	if !ok {
		respond(conn, 400, "Bad Request", "malformed request or missing Host header")
		return
	}
	port, found, err := p.resolve(p.ctx, host)
	if err != nil {
		respond(conn, 502, "Bad Gateway", "route lookup failed")
		return
	}
	if !found {
		respond(conn, 404, "Not Found", fmt.Sprintf("no route for host %q", host))
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	_ = p.handle(p.ctx, &replayConn{Conn: conn, head: buf[:n]}, port)
}

// parseHost returns the Host header value of an HTTP request head, without any port.
func parseHost(head []byte) (string, bool) {
	lines := strings.Split(string(head), "\r\n")
	if len(strings.Fields(lines[0])) != 3 {
		return "", false
	}
	for _, line := range lines[1:] {
		name, value, found := strings.Cut(line, ":")
		if !found || !strings.EqualFold(strings.TrimSpace(name), "host") {
			continue
		}
		host := strings.TrimSpace(value)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		return host, host != ""
	}
	return "", false
}

func respond(conn net.Conn, code int, reason, message string) {
	_ = conn.SetWriteDeadline(time.Now().Add(headTimeout))
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s\n",
		code, reason, len(message)+1, message)
}

// replayConn yields already-read bytes before reading the underlying conn.
type replayConn struct {
	net.Conn
	head []byte
}

func (c *replayConn) Read(b []byte) (int, error) {
	if len(c.head) > 0 {
		n := copy(b, c.head)
		c.head = c.head[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

func (c *replayConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
