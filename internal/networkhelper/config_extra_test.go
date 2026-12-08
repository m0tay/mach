package networkhelper

import (
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeStatSys struct{ Uid uint32 }

type fakeFileInfo struct {
	mode os.FileMode
	sys  any
}

func (f fakeFileInfo) Name() string       { return "network.json" }
func (f fakeFileInfo) Size() int64        { return 1 }
func (f fakeFileInfo) Mode() os.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return f.sys }

func TestLoadConfigOwnershipAndOpenErrors(t *testing.T) {
	path := shortSocket(t)
	if err := os.WriteFile(path, validConfigJSON(), 0o600); err != nil {
		t.Fatal(err)
	}
	restore := SetConfigStatForTests(func(string) (os.FileInfo, error) {
		return fakeFileInfo{mode: 0o600, sys: fakeStatSys{Uid: 0}}, nil
	})
	if _, err := LoadConfig(path); err != nil {
		t.Fatal(err)
	}
	restore()

	cases := []struct {
		name string
		stat func(string) (os.FileInfo, error)
	}{
		{"stat error", func(string) (os.FileInfo, error) { return nil, errors.New("stat failed") }},
		{"writable", func(string) (os.FileInfo, error) { return fakeFileInfo{mode: 0o660, sys: fakeStatSys{Uid: 0}}, nil }},
		{"not root", func(string) (os.FileInfo, error) { return fakeFileInfo{mode: 0o600, sys: fakeStatSys{Uid: 1}}, nil }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			restore := SetConfigStatForTests(test.stat)
			defer restore()
			if _, err := LoadConfig(path); err == nil {
				t.Fatal("invalid config metadata accepted")
			}
		})
	}

	restore = SetConfigStatForTests(func(string) (os.FileInfo, error) {
		return fakeFileInfo{mode: 0o600, sys: fakeStatSys{Uid: 0}}, nil
	})
	defer restore()
	if _, err := LoadConfig(path + "-missing"); err == nil {
		t.Fatal("missing config opened")
	}
}

func TestParseWireNetworkVariants(t *testing.T) {
	bridged, err := parseWireNetwork(wireNetwork{Name: "lan", Mode: "bridged", BridgeInterface: "en0", MTU: 1500, Healthy: true})
	if err != nil || bridged.BridgeInterface != "en0" {
		t.Fatalf("bridged network: %#v %v", bridged, err)
	}
	for _, w := range []wireNetwork{
		{Name: "private", Mode: "host"},
		{Name: "private", Mode: "host", CIDR: "bad"},
		{Name: "private", Mode: "host", CIDR: "192.168.1.0/24", Gateway: "bad"},
	} {
		if _, err := parseWireNetwork(w); err == nil {
			t.Fatalf("incomplete wire network accepted: %#v", w)
		}
	}
}

func TestServerValidationAndStarterFailure(t *testing.T) {
	base := Config{Version: 1, UID: os.Getuid(), Socket: shortSocket(t), Networks: []Network{{Name: "dev", Identity: "dev-v1", Mode: "host", MTU: 1500}}}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Version = 2 },
		func(c *Config) { c.UID = -1 },
		func(c *Config) { c.Socket = " " },
		func(c *Config) { c.Networks = nil },
		func(c *Config) {
			c.Networks = append(c.Networks, Network{Name: "dev", Identity: "other", Mode: "host"})
		},
		func(c *Config) {
			c.Networks = append(c.Networks, Network{Name: "other", Identity: "dev-v1", Mode: "host"})
		},
	} {
		cfg := base
		mutate(&cfg)
		if _, err := NewServer(cfg, func(Network) (Iface, error) { return newFakeIface(), nil }); err == nil {
			t.Fatal("invalid server config accepted")
		}
	}
	// A network whose interface fails to start stays listed as unhealthy and
	// refuses attachments; the other networks keep working.
	two := base
	two.Networks = append(append([]Network(nil), base.Networks...), Network{Name: "lan", Identity: "lan-v1", Mode: "bridged", BridgeInterface: "en0", MTU: 1500})
	server, err := NewServer(two, func(n Network) (Iface, error) {
		if n.Name == "lan" {
			return nil, errors.New("starter failed")
		}
		return newFakeIface(), nil
	})
	if err != nil {
		t.Fatalf("one failed network stopped the server: %v", err)
	}
	defer server.Close()
	deadline := time.Now().Add(5 * time.Second)
	for server.networks["lan"].pump.status().Network.Healthy {
		if time.Now().After(deadline) {
			t.Fatal("failed network still healthy")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !server.networks["dev"].pump.status().Network.Healthy {
		t.Fatal("working network marked unhealthy")
	}
	if _, _, _, err := server.attach("lan", "m1", "02:00:00:00:00:01"); err == nil || !strings.Contains(err.Error(), "unhealthy") {
		t.Fatalf("attach to failed network = %v", err)
	}
	if _, err := (failedIface{err: errors.New("x")}).Write(nil); err == nil || (failedIface{}).Close() != nil {
		t.Fatal("failedIface write/close")
	}
}

func TestFramePumpInterfaceInputAndShutdown(t *testing.T) {
	iface := newFakeIface()
	pump := newFramePump(Network{Name: "dev", MTU: 1500}, iface)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	left, right := os.NewFile(uintptr(fds[0]), "left"), os.NewFile(uintptr(fds[1]), "right")
	e := pump.attach(left, net.HardwareAddr{0x02, 0, 0, 0, 0, 1})
	if e == nil {
		t.Fatal("attach failed")
	}
	defer right.Close()
	frame := ethernetFrame(net.HardwareAddr{0x02, 0, 0, 0, 0, 2}, e.mac[:])
	iface.in <- frame
	if got := readFile(t, right); string(got) != string(frame) {
		t.Fatal("interface frame was not delivered")
	}
	invalid := make([]byte, ethernetHeader-1)
	iface.in <- invalid
	waitFor(t, time.Second, func() bool { return pump.dropped.Load() > 0 })
	pump.close()
	if pump.status().Attachments != 0 {
		t.Fatal("closed pump still has attachments")
	}
}
