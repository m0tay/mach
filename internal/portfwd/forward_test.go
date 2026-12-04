package portfwd

import (
	"context"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func freePort(t *testing.T) uint16 {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return uint16(l.Addr().(*net.TCPAddr).Port)
}

func dial(t *testing.T, port uint16) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestForwarderReconcile(t *testing.T) {
	type got struct {
		port uint16
		data string
	}
	results := make(chan got, 1)
	f := NewForwarder("127.0.0.1", func(ctx context.Context, conn net.Conn, port uint16) error {
		defer conn.Close()
		b, _ := io.ReadAll(conn)
		results <- got{port, string(b)}
		return nil
	}, nil)
	defer f.Close()
	a, b := freePort(t), freePort(t)
	f.Reconcile(t.Context(), []uint16{a, b})
	want := []uint16{a, b}
	slices.Sort(want)
	if p := f.Ports(); !slices.Equal(p, want) {
		t.Fatalf("Ports = %v, want %v", p, want)
	}
	c := dial(t, b)
	c.Write([]byte("hello"))
	c.Close()
	if r := <-results; r.port != b || r.data != "hello" {
		t.Fatalf("got %+v", r)
	}
	f.Reconcile(t.Context(), []uint16{a})
	if p := f.Ports(); !slices.Equal(p, []uint16{a}) {
		t.Fatalf("Ports = %v", p)
	}
	if c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(b)))); err == nil {
		c.Close()
		t.Fatal("removed port still accepting")
	}
}

func TestForwarderBindConflictRetried(t *testing.T) {
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(blocker.Addr().(*net.TCPAddr).Port)
	var mu sync.Mutex
	var reports []error
	f := NewForwarder("127.0.0.1", func(context.Context, net.Conn, uint16) error { return nil }, func(p uint16, err error) {
		mu.Lock()
		reports = append(reports, err)
		mu.Unlock()
	})
	defer f.Close()
	f.Reconcile(t.Context(), []uint16{port})
	if len(f.Ports()) != 0 || len(reports) != 1 || reports[0] == nil {
		t.Fatalf("ports=%v reports=%v", f.Ports(), reports)
	}
	blocker.Close()
	f.Reconcile(t.Context(), []uint16{port})
	if !slices.Equal(f.Ports(), []uint16{port}) || len(reports) != 2 || reports[1] != nil {
		t.Fatalf("ports=%v reports=%v", f.Ports(), reports)
	}
}

func TestForwarderCloseWaitsForHandlers(t *testing.T) {
	started := make(chan struct{})
	var finished atomic.Bool
	f := NewForwarder("127.0.0.1", func(ctx context.Context, conn net.Conn, port uint16) error {
		defer finished.Store(true)
		close(started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		return ctx.Err()
	}, nil)
	port := freePort(t)
	f.Reconcile(t.Context(), []uint16{port})
	c := dial(t, port)
	defer c.Close()
	<-started
	f.Close()
	if !finished.Load() {
		t.Fatal("Close returned before handler finished")
	}
	f.Close()
}
