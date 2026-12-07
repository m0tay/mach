package portfwd

import (
	"bytes"
	"net"
	"testing"
)

func TestU9PortForwardingPureEdges(t *testing.T) {
	for _, head := range [][]byte{[]byte("bad\r\n\r\n"), []byte("GET / HTTP/1.1\r\nX: y\r\n\r\n"), []byte("GET / HTTP/1.1\r\nHost:\r\n\r\n")} {
		if host, ok := parseHost(head); ok || host != "" {
			t.Fatalf("parseHost=%q,%v", host, ok)
		}
	}
	if host, ok := parseHost([]byte("GET / HTTP/1.1\r\nHost: web.mach.local:8080\r\n\r\n")); !ok || host != "web.mach.local" {
		t.Fatalf("host=%q,%v", host, ok)
	}
	base := &u9NetConn{Reader: bytes.NewReader([]byte("tail"))}
	replay := &replayConn{Conn: base, head: []byte("head")}
	first, second := make([]byte, 8), make([]byte, 8)
	n, _ := replay.Read(first)
	n2, _ := replay.Read(second)
	if string(first[:n]) != "head" || string(second[:n2]) != "tail" {
		t.Fatalf("replay=%q/%q", first[:n], second[:n2])
	}
}

type u9NetConn struct {
	net.Conn
	*bytes.Reader
}

func (c *u9NetConn) Read(p []byte) (int, error) { return c.Reader.Read(p) }
