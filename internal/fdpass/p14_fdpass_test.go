package fdpass

import (
	"errors"
	"net"
	"os"
	"testing"
)

type p14Listener struct {
	conn net.Conn
	err  error
}

func (l *p14Listener) Accept() (net.Conn, error) {
	if l.conn != nil {
		c := l.conn
		l.conn = nil
		return c, nil
	}
	return nil, l.err
}
func (l *p14Listener) Close() error   { return nil }
func (l *p14Listener) Addr() net.Addr { return &net.UnixAddr{Name: "p14", Net: "unix"} }

func TestP14FDServeListenerBranches(t *testing.T) {
	if err := ServeListener(&p14Listener{err: net.ErrClosed}, NewRegistry(0)); err != nil {
		t.Fatal(err)
	}
	want := errors.New("accept failed")
	if err := ServeListener(&p14Listener{err: want}, NewRegistry(0)); !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
	a, b := net.Pipe()
	if err := ServeListener(&p14Listener{conn: a, err: net.ErrClosed}, NewRegistry(0)); err != nil {
		t.Fatal(err)
	}
	_ = b.Close()
}

func TestP14FDSendErrors(t *testing.T) {
	if _, err := Send("/private/tmp/mg-P14/no-such-socket", nil); err == nil {
		t.Fatal("nil fd accepted")
	}
	f, err := os.CreateTemp(t.TempDir(), "f")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := Send("/private/tmp/mg-P14/no-such-socket", f); err == nil {
		t.Fatal("missing listener accepted")
	}
}
