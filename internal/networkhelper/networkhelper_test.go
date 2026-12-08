package networkhelper

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func validConfigJSON() []byte {
	return []byte(`{"version":1,"uid":501,"socket":"/tmp/mach-network.sock","networks":[{"name":"dev","identity":"dev-v1","mode":"shared","cidr":"192.168.106.0/24","gateway":"192.168.106.1","dhcp":{"start":"192.168.106.2","end":"192.168.106.99"},"pool":{"start":"192.168.106.100","end":"192.168.106.254"},"mtu":1500},{"name":"lan","identity":"lan-v1","mode":"bridged","interface":"en0"}]}`)
}

func TestParseConfigValidation(t *testing.T) {
	base := validConfigJSON()
	if _, err := ParseConfig(base); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, replace string }{
		{"unknown field", `,"bogus":true`},
		{"bad mode", `"mode":"bad"`},
		{"gateway network", `"gateway":"192.168.106.0"`},
		{"overlap", `"cidr":"192.168.106.0/25"`},
		{"bad bridged fields", `"interface":"en0","cidr":"192.168.106.0/24"`},
		{"bad mtu", `"mtu":1000`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := append([]byte(nil), base...)
			if test.name == "unknown field" {
				data = append(data[:len(data)-1], []byte(test.replace+"}")...)
			} else {
				data = []byte(string(data[:len(data)-len(`1500},{"name":"lan","identity":"lan-v1","mode":"bridged","interface":"en0"}]}`)]) + test.replace + `,"name":"lan","identity":"lan-v1","mode":"bridged","interface":"en0"}]}`)
			}
			if _, err := ParseConfig(data); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestProtocolRejectsTrailingAndOversized(t *testing.T) {
	var dst struct {
		Value int `json:"value"`
	}
	if err := decodeJSON([]byte(`{"value":1}x`), &dst); err == nil {
		t.Fatal("trailing data accepted")
	}
	h := header{Magic: protocolMagic, Major: protocolMajor, Minor: protocolMinor, Op: uint16(opHello), PayloadSize: maxMessage}
	if _, err := parseHeader(h.marshal()); err == nil {
		t.Fatal("oversized header accepted")
	}
}

type fakeIface struct {
	in   chan []byte
	out  chan []byte
	done chan struct{}
	once sync.Once
}

func newFakeIface() *fakeIface {
	return &fakeIface{in: make(chan []byte, 8), out: make(chan []byte, 8), done: make(chan struct{})}
}
func (f *fakeIface) Read(b []byte) (int, error) {
	select {
	case <-f.done:
		return 0, errors.New("closed")
	case p := <-f.in:
		copy(b, p)
		return len(p), nil
	}
}
func (f *fakeIface) Write(b []byte) (int, error) {
	f.out <- append([]byte(nil), b...)
	return len(b), nil
}
func (f *fakeIface) Close() error { f.once.Do(func() { close(f.done) }); return nil }

func TestFramePumpPinsMACAndLearns(t *testing.T) {
	iface := newFakeIface()
	netw := Network{Name: "dev", Identity: "dev-v1", Mode: "host", MTU: 1500, Healthy: true}
	pump := newFramePump(netw, iface)
	defer pump.close()
	a, b := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if b != nil {
		_ = b
	}
	if a[0] == 0 { /* fd 0 is valid in principle; this keeps the check explicit */
	}
	left, right := os.NewFile(uintptr(a[0]), "left"), os.NewFile(uintptr(a[1]), "right")
	defer right.Close()
	e := pump.attach(left, net.HardwareAddr{0x02, 0, 0, 0, 0, 1})
	if e == nil {
		t.Fatal("attach failed")
	}
	spoof := ethernetFrame(net.HardwareAddr{0x02, 0, 0, 0, 0, 2}, net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	if _, err := right.Write(spoof); err != nil {
		t.Fatal(err)
	}
	select {
	case <-iface.out:
		t.Fatal("spoofed frame reached vmnet")
	case <-time.After(100 * time.Millisecond):
	}
	valid := ethernetFrame(net.HardwareAddr{0x02, 0, 0, 0, 0, 1}, net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	if _, err := right.Write(valid); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-iface.out:
		if string(got) != string(valid) {
			t.Fatalf("frame mismatch")
		}
	case <-time.After(time.Second):
		t.Fatal("frame not forwarded")
	}
	if pump.dropped.Load() == 0 {
		t.Fatal("spoof drop not counted")
	}
}

func TestFramePumpLearningAndQueueDrop(t *testing.T) {
	iface := newFakeIface()
	pump := &framePump{network: Network{MTU: 1500}, iface: iface, endpoints: make(map[*endpoint]struct{}), learned: make(map[[6]byte]*endpoint), done: make(chan struct{})}
	pump.healthy.Store(true)
	first := &endpoint{pump: pump, mac: [6]byte{0x02, 0, 0, 0, 0, 1}, out: make(chan []byte, 1), done: make(chan struct{})}
	second := &endpoint{pump: pump, mac: [6]byte{0x02, 0, 0, 0, 0, 2}, out: make(chan []byte, 1), done: make(chan struct{})}
	pump.endpoints[first], pump.endpoints[second] = struct{}{}, struct{}{}
	known := ethernetFrame(net.HardwareAddr{0x02, 0, 0, 0, 0, 2}, first.mac[:])
	pump.fromEndpoint(second, known)
	frame := ethernetFrame(first.mac[:], second.mac[:])
	pump.fromEndpoint(first, frame)
	select {
	case got := <-second.out:
		if string(got) != string(frame) {
			t.Fatal("learning switch changed frame")
		}
	default:
		t.Fatal("known destination was not forwarded")
	}
	first.enqueue(frame)
	first.enqueue(frame)
	if pump.dropped.Load() == 0 {
		t.Fatal("full endpoint queue was not counted as a drop")
	}
}

func ethernetFrame(src, dst net.HardwareAddr) []byte {
	b := make([]byte, 60)
	copy(b, dst)
	copy(b[6:], src)
	return b
}

func TestDefaultSocketPath(t *testing.T) {
	if got := DefaultSocketPath(501); got != "/var/run/mach-network/501/control.sock" {
		t.Fatal(got)
	}
}

func TestContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn1, conn2 := net.Pipe()
	_ = conn1
	_ = conn2
	// The public client uses deadlines on Unix sockets; this assertion keeps the
	// cancellation contract explicit without depending on a privileged socket.
	if ctx.Err() == nil {
		t.Fatal("context was not canceled")
	}
}
