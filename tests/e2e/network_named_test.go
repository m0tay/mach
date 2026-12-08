//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/networkhelper"
	"github.com/m0tay/mach/tests/e2e/harness"
)

// n6NullIface stands in for vmnet: it drops frames sent to the host and
// never delivers any. The helper's frame pump still switches frames between
// attached VMs, so two VMs on the named network reach each other with no
// root, no vmnet, and no host interface.
type n6NullIface struct {
	once   sync.Once
	closed chan struct{}
}

func (i *n6NullIface) Read([]byte) (int, error)    { <-i.closed; return 0, errors.New("closed") }
func (i *n6NullIface) Write(b []byte) (int, error) { return len(b), nil }
func (i *n6NullIface) Close() error {
	i.once.Do(func() { close(i.closed) })
	return nil
}

// n6StartHelper runs a test-owned mach-networkd server in this process on a
// short private socket, as the current user.
func n6StartHelper(t *testing.T) (socket string, stop func()) {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "mn")
	if err != nil {
		t.Fatal(err)
	}
	socket = filepath.Join(dir, "c.sock")
	config := networkhelper.Config{
		Version: 1, UID: os.Getuid(), Socket: socket,
		Networks: []networkhelper.Network{{
			Name: "e2enet", Identity: "e2enet-v1", Mode: "host",
			CIDR:      netip.MustParsePrefix("192.168.231.0/24"),
			Gateway:   netip.MustParseAddr("192.168.231.1"),
			DHCPStart: netip.MustParseAddr("192.168.231.2"),
			DHCPEnd:   netip.MustParseAddr("192.168.231.20"),
			PoolStart: netip.MustParseAddr("192.168.231.100"),
			PoolEnd:   netip.MustParseAddr("192.168.231.120"),
			MTU:       1500,
		}},
	}
	server, err := networkhelper.NewServer(config, func(networkhelper.Network) (networkhelper.Iface, error) {
		return &n6NullIface{closed: make(chan struct{})}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, listener) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			server.Close()
			<-done
			_ = os.RemoveAll(dir)
		})
	}
	t.Cleanup(stop)
	return socket, stop
}

type n6Attachment struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	MAC     string `json:"mac_address"`
	State   string `json:"state"`
}

func n6Network(t *testing.T, e *harness.Env, name string) n6Attachment {
	t.Helper()
	result := e.MustMachctl("vm", "inspect", name, "--json")
	var response struct {
		Machine struct {
			Network *n6Attachment `json:"network"`
		} `json:"machine"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &response); err != nil || response.Machine.Network == nil {
		t.Fatalf("inspect %s: no network attachment: %v\n%s", name, err, result.Stdout)
	}
	return *response.Machine.Network
}

// TestNamedNetworkWithoutRoot proves a named network end to end with an
// unprivileged in-process helper: static pool addresses, VM-to-VM traffic
// (which NAT cannot do), address stability across a VM restart, network ls,
// and a clear failure while the helper is down.
func TestNamedNetworkWithoutRoot(t *testing.T) {
	socket, stopHelper := n6StartHelper(t)
	e := harness.Start(t, harness.NetworkHelperSocket(socket))
	harness.Covers("vm create", "vm restart", "vm inspect", "network ls", "network inspect", "network status")

	a := e.VM("debian", harness.NamedNetwork("e2enet"))
	b := e.VM("debian", harness.NamedNetwork("e2enet"))
	netA, netB := n6Network(t, e, a), n6Network(t, e, b)
	t.Logf("%s=%+v %s=%+v", a, netA, b, netB)
	if netA.Address == netB.Address || !strings.HasPrefix(netA.Address, "192.168.231.1") || !strings.HasPrefix(netB.Address, "192.168.231.1") {
		t.Fatalf("pool addresses: %s and %s", netA.Address, netB.Address)
	}
	ipB, _, _ := strings.Cut(netB.Address, "/")

	t.Run("vm-to-vm", func(t *testing.T) {
		if result := e.Mach("-m", a, "ip", "-4", "-o", "addr"); !strings.Contains(result.Stdout, strings.Split(netA.Address, "/")[0]) {
			t.Fatalf("guest %s lacks its static address %s:\n%s%s", a, netA.Address, result.Stdout, result.Stderr)
		}
		result := e.Mach("-m", a, "ping", "-c", "3", "-W", "2", ipB)
		if result.Code != 0 {
			t.Fatalf("ping %s -> %s over e2enet: exit %d\n%s%s", a, ipB, result.Code, result.Stdout, result.Stderr)
		}
	})

	t.Run("network-ls", func(t *testing.T) {
		result := e.MustMachctl("network", "ls")
		if !strings.Contains(result.Stdout, "e2enet") || !strings.Contains(result.Stdout, "healthy") {
			t.Fatalf("network ls:\n%s", result.Stdout)
		}
		inspect := e.MustMachctl("network", "inspect", "e2enet")
		if !strings.Contains(inspect.Stdout, a) || !strings.Contains(inspect.Stdout, b) {
			t.Fatalf("network inspect lacks attached VMs:\n%s", inspect.Stdout)
		}
	})

	t.Run("address-stable-across-restart", func(t *testing.T) {
		e.MustMachctl("vm", "restart", a)
		if after := n6Network(t, e, a); after.Address != netA.Address || after.MAC != netA.MAC {
			t.Fatalf("attachment changed across restart: %+v -> %+v", netA, after)
		}
		if result := e.Mach("-m", a, "ping", "-c", "2", "-W", "2", ipB); result.Code != 0 {
			t.Fatalf("ping after restart: exit %d\n%s%s", result.Code, result.Stdout, result.Stderr)
		}
	})

	t.Run("helper-down", func(t *testing.T) {
		stopHelper()
		deadline := time.Now().Add(time.Minute)
		for n6Network(t, e, b).State != "degraded" {
			if time.Now().After(deadline) {
				t.Fatalf("%s not degraded after the helper stopped: %+v", b, n6Network(t, e, b))
			}
			time.Sleep(2 * time.Second)
		}
		e.MustMachctl("vm", "stop", b)
		if result := e.Machctl("vm", "start", b); result.Code == 0 {
			t.Fatalf("%s started without its helper (must not fall back to NAT)", b)
		}
		ls := e.MustMachctl("network", "ls")
		if !strings.Contains(ls.Stdout, "helper: unavailable") {
			t.Fatalf("network ls with helper down:\n%s", ls.Stdout)
		}
	})
}
