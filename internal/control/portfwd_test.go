package control

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
)

func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestManagedPortForwarding(t *testing.T) {
	root, err := os.MkdirTemp("/private/tmp", "pf")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("MACH_PROXY_ADDRESS", "127.0.0.1:0")
	port, other := freeTCPPort(t), freeTCPPort(t)

	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	docker, err := net.Listen("unix", filepath.Join(root, "run", "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	dockerSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `[{"Names":["/web"],"Image":"nginx","Ports":[{"PublicPort":%d,"Type":"tcp"}]},{"Names":["/db"],"Image":"postgres","Ports":[{"PublicPort":%d,"Type":"tcp"}]}]`, port, other)
	})}
	go dockerSrv.Serve(docker)
	defer dockerSrv.Close()

	controller, err := listenLocal(SocketPath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	opened := make(chan *api.ProxyOpen, 4)
	rpc := grpc.NewServer()
	api.RegisterMachineServiceServer(rpc, k3sEchoFixture{opened: opened})
	go rpc.Serve(controller)
	defer rpc.Stop()

	s := &server{root: root}
	s.startManagedPortForwarding("fixture-id")
	s.startManagedPortForwarding("fixture-id") // no-op when running
	defer s.stopManagedPortForwarding()
	pf := s.portForwarding
	if pf == nil || pf.proxy == nil {
		t.Fatal("port forwarding or proxy did not start")
	}

	echo := func(address, prefix string) string {
		t.Helper()
		var conn net.Conn
		for range 100 {
			if conn, err = net.Dial("tcp", address); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, prefix); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len(prefix))
		if _, err := io.ReadFull(conn, buf); err != nil {
			t.Fatal(err)
		}
		return string(buf)
	}
	forwarded := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if got := echo(forwarded, "ping"); got != "ping" {
		t.Fatalf("forwarded payload = %q", got)
	}
	select {
	case open := <-opened:
		if open.GetMachine() != "fixture-id" || open.GetAddress() != forwarded {
			t.Fatalf("guest endpoint = %#v", open)
		}
	case <-time.After(time.Second):
		t.Fatal("guest endpoint was not opened")
	}

	// The proxy routes by Host to the container's first published port.
	if got := echo(pf.proxy.Addr().String(), "GET / HTTP/1.1\r\nHost: web.mach.local\r\n\r\n"); got == "" {
		t.Fatal("proxy relayed nothing")
	}
	select {
	case open := <-opened:
		if open.GetAddress() != forwarded {
			t.Fatalf("proxy endpoint = %#v", open)
		}
	case <-time.After(time.Second):
		t.Fatal("proxy did not open guest endpoint")
	}
	conn, err := net.Dial("tcp", pf.proxy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: nope.mach.local\r\n\r\n")
	line, _ := bufio.NewReader(conn).ReadString('\n')
	conn.Close()
	if line == "" || line[9:12] != "404" {
		t.Fatalf("unknown host response = %q", line)
	}

	// Event dedupe: exactly one bound event for the port across repeated polls.
	time.Sleep(portForwardInterval + 300*time.Millisecond)
	bound := 0
	events, _ := s.events.snapshot(0)
	for _, e := range events {
		if e.GetKind() == "portforward.bound" && e.GetResource() == strconv.Itoa(port) {
			bound++
		}
	}
	if bound != 1 {
		t.Fatalf("bound events = %d", bound)
	}

	s.stopManagedPortForwarding()
	s.stopManagedPortForwarding()
	if s.portForwarding != nil {
		t.Fatal("port forwarding still set after stop")
	}
	if _, err := net.DialTimeout("tcp", forwarded, 200*time.Millisecond); err == nil {
		t.Fatal("forwarded port still accepted connections after stop")
	}
	stopped := 0
	events, _ = s.events.snapshot(0)
	for _, e := range events {
		if e.GetKind() == "portforward.stopped" {
			stopped++
		}
	}
	if stopped != 1 {
		t.Fatalf("stopped events = %d", stopped)
	}
}

func TestReportPortForwardDeduplicates(t *testing.T) {
	s := &server{}
	pf := &managedPortForwarding{states: map[uint16]string{}}
	for _, err := range []error{nil, nil, io.ErrClosedPipe, io.ErrClosedPipe, nil} {
		s.reportPortForward(pf, 80, err)
	}
	events, _ := s.events.snapshot(0)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.GetKind())
	}
	want := []string{"portforward.bound", "portforward.unavailable", "portforward.bound"}
	if fmt.Sprint(kinds) != fmt.Sprint(want) {
		t.Fatalf("events = %v", kinds)
	}
}

func TestPortForwardingDropsListenersAfterRepeatedPollFailures(t *testing.T) {
	root, err := os.MkdirTemp("/private/tmp", "pf")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	old := portForwardInterval
	portForwardInterval = 20 * time.Millisecond
	defer func() { portForwardInterval = old }()
	t.Setenv("MACH_PROXY_ADDRESS", "127.0.0.1:0")
	port := freeTCPPort(t)
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	docker, err := net.Listen("unix", filepath.Join(root, "run", "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var failing atomic.Bool
	dockerSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failing.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, `[{"Names":["/web"],"Image":"nginx","Ports":[{"PublicPort":%d,"Type":"tcp"}]}]`, port)
	})}
	go dockerSrv.Serve(docker)
	defer dockerSrv.Close()
	controller, err := listenLocal(SocketPath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	rpc := grpc.NewServer()
	api.RegisterMachineServiceServer(rpc, k3sEchoFixture{opened: make(chan *api.ProxyOpen, 4)})
	go rpc.Serve(controller)
	defer rpc.Stop()

	s := &server{root: root}
	s.startManagedPortForwarding("fixture-id")
	defer s.stopManagedPortForwarding()
	bound := func() bool { return len(s.portForwarding.forwarder.Ports()) == 1 }
	waitFor := func(want bool) {
		t.Helper()
		for range 200 {
			if bound() == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("bound = %v, want %v", !want, want)
	}
	waitFor(true)
	failing.Store(true)
	waitFor(false)
	failing.Store(false)
	waitFor(true)
}
