package networkhelper

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func shortSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "nh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "control.sock")
}

func streamConfig(socket string, uid int) Config {
	return Config{
		Version: 1,
		UID:     uid,
		Socket:  socket,
		Networks: []Network{{
			Name:      "dev",
			Identity:  "dev-v1",
			Mode:      "host",
			CIDR:      netip.MustParsePrefix("192.168.11.0/24"),
			Gateway:   netip.MustParseAddr("192.168.11.1"),
			DHCPStart: netip.MustParseAddr("192.168.11.2"),
			DHCPEnd:   netip.MustParseAddr("192.168.11.20"),
			PoolStart: netip.MustParseAddr("192.168.11.30"),
			PoolEnd:   netip.MustParseAddr("192.168.11.200"),
			MTU:       1500,
		}},
	}
}

func startStreamServer(t *testing.T) (*Server, *Client, *fakeIface, string, chan error) {
	t.Helper()
	socket := shortSocket(t)
	cfg := streamConfig(socket, os.Getuid())
	iface := newFakeIface()
	server, err := NewServer(cfg, func(Network) (Iface, error) { return iface, nil })
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, ln) }()
	client, err := Dial(context.Background(), socket)
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		cancel()
		_ = server.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Errorf("server did not stop")
		}
	})
	return server, client, iface, socket, done
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition did not become true")
}

func readFile(t *testing.T, f *os.File) []byte {
	t.Helper()
	result := make(chan []byte, 1)
	errs := make(chan error, 1)
	go func() {
		b := make([]byte, maxFrame)
		n, err := f.Read(b)
		if err != nil {
			errs <- err
			return
		}
		result <- append([]byte(nil), b[:n]...)
	}()
	select {
	case b := <-result:
		return b
	case err := <-errs:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("frame was not delivered")
	}
	return nil
}

func TestStreamRoundTripAllOperationsAndAttachment(t *testing.T) {
	_, client, iface, socket, _ := startStreamServer(t)
	info, err := client.Hello(context.Background())
	if err != nil || info.Major != protocolMajor || info.Build != "mach-networkd" {
		t.Fatalf("hello: %#v %v", info, err)
	}
	networks, err := client.ListNetworks(context.Background())
	if err != nil || len(networks) != 1 || networks[0].Name != "dev" || !networks[0].Healthy {
		t.Fatalf("list: %#v %v", networks, err)
	}
	statuses, err := client.Status(context.Background(), "dev")
	if err != nil || len(statuses) != 1 || statuses[0].Attachments != 0 {
		t.Fatalf("initial status: %#v %v", statuses, err)
	}

	mac := net.HardwareAddr{0x02, 0, 0, 0, 0, 1}
	attachment, file, err := client.Attach(context.Background(), "dev", "machine-1", mac)
	if err != nil {
		t.Fatal(err)
	}
	if attachment.MTU != 1500 || file == nil || !bytes.Equal(attachment.MAC, mac) {
		t.Fatalf("attachment: %#v %v", attachment, file)
	}
	frame := ethernetFrame(mac, net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	if _, err := file.Write(frame); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-iface.out:
		if string(got) != string(frame) {
			t.Fatalf("outbound frame changed")
		}
	case <-time.After(time.Second):
		t.Fatal("frame did not reach fake vmnet")
	}
	reverse := ethernetFrame(net.HardwareAddr{0x02, 0, 0, 0, 0, 2}, mac)
	iface.in <- reverse
	if got := readFile(t, file); string(got) != string(reverse) {
		t.Fatalf("reverse frame changed")
	}

	if _, _, err := client.Attach(context.Background(), "missing", "machine-2", mac); err == nil || !strings.Contains(err.Error(), "network not found") {
		t.Fatalf("unknown network: %v", err)
	}
	if _, _, err := client.Attach(context.Background(), "dev", "machine-2", net.HardwareAddr{1, 0, 0, 0, 0, 2}); err == nil {
		t.Fatal("bad MAC accepted")
	}
	if _, _, err := client.Attach(context.Background(), "dev", "machine-2", mac); err == nil || !strings.Contains(err.Error(), "already attached") {
		t.Fatalf("duplicate MAC: %v", err)
	}
	if _, err := client.Status(context.Background(), "missing"); err == nil || !strings.Contains(err.Error(), "network not found") {
		t.Fatalf("unknown status network: %v", err)
	}

	waitFor(t, time.Second, func() bool {
		status, err := client.Status(context.Background(), "dev")
		return err == nil && len(status) == 1 && status[0].Rx >= 2 && status[0].Tx >= 2
	})
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	// Closing the VM's datagram end alone gives the helper no EOF; the
	// attachment ends with the control connection that made it.
	if status, err := client.Status(context.Background(), "dev"); err != nil || status[0].Attachments != 1 {
		t.Fatalf("attachment dropped before its connection closed: %#v %v", status, err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	observer, err := Dial(context.Background(), socket)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	waitFor(t, time.Second, func() bool {
		status, err := observer.Status(context.Background(), "dev")
		return err == nil && len(status) == 1 && status[0].Attachments == 0
	})
}

func TestStreamRejectsPeerAndMalformedFrames(t *testing.T) {
	server, _, iface, socket, _ := startStreamServer(t)
	_ = iface

	// A helper configured for another UID rejects this process as a peer.
	otherSocket := shortSocket(t)
	other, err := NewServer(streamConfig(otherSocket, os.Getuid()+1), func(Network) (Iface, error) { return newFakeIface(), nil })
	if err != nil {
		t.Fatal(err)
	}
	otherLn, err := net.Listen("unix", otherSocket)
	if err != nil {
		t.Fatal(err)
	}
	otherCtx, otherCancel := context.WithCancel(context.Background())
	t.Cleanup(func() { otherCancel(); other.Close() })
	go func() { _ = other.Serve(otherCtx, otherLn) }()
	badClient, err := Dial(context.Background(), otherSocket)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badClient.Hello(context.Background()); err == nil {
		t.Fatal("wrong peer uid was accepted")
	}
	_ = badClient.Close()

	raw, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	uc := raw.(*net.UnixConn)
	validHello := []byte(`{"major":1,"minor":0}`)
	writeRaw := func(h header, payload []byte) {
		t.Helper()
		if _, err := uc.Write(append(h.marshal(), payload...)); err != nil {
			t.Fatal(err)
		}
	}
	readRaw := func() response {
		t.Helper()
		packet, fds, err := readPacket(context.Background(), uc)
		if err != nil {
			t.Fatal(err)
		}
		if len(fds) != 0 {
			closeFDs(fds)
			t.Fatal("unexpected response fd")
		}
		var r response
		if err := decodeJSON(packet[headerSize:], &r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	writeRaw(header{Magic: protocolMagic, Major: 99, Minor: 0, Op: uint16(opHello), RequestID: 1, PayloadSize: uint32(len(validHello))}, validHello)
	if r := readRaw(); r.OK || !strings.Contains(r.Error, "major mismatch") {
		t.Fatalf("major mismatch response: %#v", r)
	}
	_ = uc.Close()

	raw, err = net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	uc = raw.(*net.UnixConn)
	trailing := append(append([]byte(nil), validHello...), 'x')
	writeRaw(header{Magic: protocolMagic, Major: protocolMajor, Op: uint16(opHello), RequestID: 2, PayloadSize: uint32(len(trailing))}, trailing)
	if r := readRaw(); r.OK || !strings.Contains(r.Error, "trailing payload") {
		t.Fatalf("trailing response: %#v", r)
	}
	writeRaw(header{Magic: protocolMagic, Major: protocolMajor, Op: 99, RequestID: 5, PayloadSize: uint32(len([]byte(`{}`)))}, []byte(`{}`))
	if r := readRaw(); r.OK || !strings.Contains(r.Error, "unknown operation") {
		t.Fatalf("unknown operation response: %#v", r)
	}
	_ = uc.Close()

	raw, err = net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	uc = raw.(*net.UnixConn)
	writeRaw(header{Magic: protocolMagic, Major: protocolMajor, Op: uint16(opHello), RequestID: 3, PayloadSize: maxMessage}, nil)
	if _, _, err := readPacket(context.Background(), uc); err == nil {
		t.Fatal("oversized header was accepted")
	}
	_ = uc.Close()

	raw, err = net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	uc = raw.(*net.UnixConn)
	writeRaw(header{Magic: protocolMagic, Major: protocolMajor, Op: uint16(opHello), RequestID: 4, PayloadSize: 10}, []byte("short"))
	if err := uc.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readPacket(context.Background(), uc); err == nil {
		t.Fatal("truncated payload was accepted")
	}
	_ = uc.Close()

	server.Close()
}

func TestClientDeadlineOnConnectedStream(t *testing.T) {
	socket := shortSocket(t)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	client, err := Dial(context.Background(), socket)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	serverConn := <-accepted
	defer serverConn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := client.Hello(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline error: %v", err)
	}
}

func TestListenAndServeShutdownRemovesSocket(t *testing.T) {
	socket := shortSocket(t)
	dir := filepath.Dir(socket)
	if os.Geteuid() == 0 {
		if err := os.Chown(dir, 0, -1); err != nil {
			t.Fatal(err)
		}
	}
	server, err := NewServer(streamConfig(socket, os.Getuid()), func(Network) (Iface, error) { return newFakeIface(), nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe(ctx) }()
	waitFor(t, time.Second, func() bool { _, err := os.Stat(socket); return err == nil })
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second): // generous: the full suite runs in parallel
		t.Fatal("ListenAndServe did not stop")
	}
	cancel()
	if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket remains after shutdown: %v", err)
	}
}

func TestFramePumpFloodUnicastAndDrops(t *testing.T) {
	iface := newFakeIface()
	pump := newFramePump(Network{Name: "dev", MTU: 1500}, iface)
	defer pump.close()
	fds1, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	fds2, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	left1, right1 := os.NewFile(uintptr(fds1[0]), "left1"), os.NewFile(uintptr(fds1[1]), "right1")
	left2, right2 := os.NewFile(uintptr(fds2[0]), "left2"), os.NewFile(uintptr(fds2[1]), "right2")
	defer right1.Close()
	defer right2.Close()
	e1 := pump.attach(left1, net.HardwareAddr{0x02, 0, 0, 0, 0, 1})
	e2 := pump.attach(left2, net.HardwareAddr{0x02, 0, 0, 0, 0, 2})
	if e1 == nil || e2 == nil {
		t.Fatal("attachments failed")
	}
	unknown := ethernetFrame(e1.mac[:], net.HardwareAddr{0x02, 0, 0, 0, 0, 9})
	pump.fromEndpoint(e1, unknown)
	if got := readFile(t, right2); string(got) != string(unknown) {
		t.Fatal("unknown destination did not flood")
	}
	if _, err := ifaceOut(iface); err != nil {
		t.Fatal(err)
	}
	learn := ethernetFrame(e2.mac[:], e1.mac[:])
	pump.fromEndpoint(e2, learn)
	_ = readFile(t, right1)
	unicast := ethernetFrame(e1.mac[:], e2.mac[:])
	pump.fromEndpoint(e1, unicast)
	if got := readFile(t, right2); string(got) != string(unicast) {
		t.Fatal("known destination was not forwarded")
	}
	bad := ethernetFrame(net.HardwareAddr{0x02, 0, 0, 0, 0, 8}, e2.mac[:])
	pump.fromEndpoint(e1, bad)
	if pump.dropped.Load() == 0 {
		t.Fatal("invalid source was not dropped")
	}
}

func ifaceOut(iface *fakeIface) ([]byte, error) {
	select {
	case frame := <-iface.out:
		return frame, nil
	case <-time.After(time.Second):
		return nil, io.ErrNoProgress
	}
}

func TestCloseEndsLiveClientConnections(t *testing.T) {
	server, client, _, _, _ := startStreamServer(t)
	if _, err := client.Hello(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := client.Hello(ctx); err == nil {
		t.Fatal("client still served after the helper closed")
	}
}
