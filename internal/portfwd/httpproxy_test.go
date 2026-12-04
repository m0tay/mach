package portfwd

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func startProxy(t *testing.T, resolve func(context.Context, string) (uint16, bool, error), handle Handler) *Proxy {
	t.Helper()
	p, err := ListenProxy("127.0.0.1:0", resolve, handle)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Serve(t.Context()) }()
	t.Cleanup(func() {
		p.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return p
}

func okResolve(_ context.Context, host string) (uint16, bool, error) {
	if host == "web.mach.local" {
		return 8080, true, nil
	}
	return 0, false, nil
}

func roundTrip(t *testing.T, p *Proxy, writes ...string) string {
	t.Helper()
	c, err := net.Dial("tcp", p.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	for _, w := range writes {
		c.Write([]byte(w))
		time.Sleep(10 * time.Millisecond)
	}
	b, _ := io.ReadAll(c)
	return string(b)
}

func TestProxyRoutesWithReplay(t *testing.T) {
	handle := func(ctx context.Context, conn net.Conn, port uint16) error {
		defer conn.Close()
		buf := make([]byte, 4096)
		var got strings.Builder
		for !strings.HasSuffix(got.String(), "BODY") {
			n, err := conn.Read(buf)
			got.Write(buf[:n])
			if err != nil {
				break
			}
		}
		conn.Write([]byte(strings.ToUpper(got.String()[:3]) + "|" + got.String()[len(got.String())-4:] + "|" + string(rune('0'+port%10))))
		return nil
	}
	p := startProxy(t, okResolve, handle)
	// Header split across writes, Host mixed case, body in the same final write.
	got := roundTrip(t, p, "POST / HTT", "P/1.1\r\nhOsT: web.mach.local:80\r\nX: y\r\n", "\r\nBODY")
	if got != "POS|BODY|0" {
		t.Fatalf("got %q", got)
	}
}

func TestProxyErrors(t *testing.T) {
	handle := func(context.Context, net.Conn, uint16) error { t.Error("handler called"); return nil }
	resolve := func(ctx context.Context, host string) (uint16, bool, error) {
		if host == "err.mach.local" {
			return 0, false, errors.New("boom")
		}
		return okResolve(ctx, host)
	}
	p := startProxy(t, resolve, handle)
	tests := []struct {
		name, req, status string
	}{
		{"404", "GET / HTTP/1.1\r\nHost: nope.mach.local\r\n\r\n", "HTTP/1.1 404 Not Found"},
		{"502", "GET / HTTP/1.1\r\nHost: err.mach.local\r\n\r\n", "HTTP/1.1 502 Bad Gateway"},
		{"400 no host", "GET / HTTP/1.1\r\nX: y\r\n\r\n", "HTTP/1.1 400 Bad Request"},
		{"400 malformed", "garbage\r\nHost: web.mach.local\r\n\r\n", "HTTP/1.1 400 Bad Request"},
		{"431", "GET / HTTP/1.1\r\nHost: web.mach.local\r\nX: " + strings.Repeat("a", 9000) + "\r\n\r\n", "HTTP/1.1 431 Request Header Fields Too Large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := roundTrip(t, p, tc.req)
			if !strings.HasPrefix(got, tc.status+"\r\n") || !strings.Contains(got, "Connection: close\r\n") {
				t.Fatalf("got %q", got)
			}
		})
	}
}
