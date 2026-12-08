package control

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/networkhelper"
)

func testPrivateNetwork() networkhelper.Network {
	return networkhelper.Network{
		Name: "dev", Identity: "dev-v1", Mode: "shared", CIDR: mustPrefix("192.168.106.0/24"),
		Gateway: mustAddr("192.168.106.1"), PoolStart: mustAddr("192.168.106.100"), PoolEnd: mustAddr("192.168.106.102"),
		MTU: 1500, Healthy: true,
	}
}

func mustAddr(value string) netip.Addr {
	return netip.MustParseAddr(value)
}

func mustPrefix(value string) netip.Prefix {
	return netip.MustParsePrefix(value)
}

func TestMachineNetworkAllocationUsesLowestFreeAddress(t *testing.T) {
	root := t.TempDir()
	machines := filepath.Join(root, "machines")
	if err := os.MkdirAll(filepath.Join(machines, "one"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(machines, "pending"), 0o700); err != nil {
		t.Fatal(err)
	}
	network := testPrivateNetwork()
	for directory, address := range map[string]string{"one": "192.168.106.100/24", "pending": "192.168.106.101/24"} {
		if err := writeMachineNetwork(filepath.Join(machines, directory), machineNetworkMarker{Name: network.Name, Identity: network.Identity, MAC: "02:00:00:00:00:01", Address: address}); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(machines, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	marker, err := allocateMachineNetwork(legacy.State{Config: legacy.Config{MachinesDir: machines}}, network, "machine-3", target)
	if err != nil {
		t.Fatal(err)
	}
	if marker.Address != "192.168.106.102/24" || marker.MAC == "02:00:00:00:00:01" {
		t.Fatalf("allocation = %+v", marker)
	}
	if err := os.Remove(filepath.Join(machines, "one", machineNetworkFile)); err != nil {
		t.Fatal(err)
	}
	target2 := filepath.Join(machines, "target2")
	if err := os.Mkdir(target2, 0o700); err != nil {
		t.Fatal(err)
	}
	marker, err = allocateMachineNetwork(legacy.State{Config: legacy.Config{MachinesDir: machines}}, network, "machine-4", target2)
	if err != nil || marker.Address != "192.168.106.100/24" {
		t.Fatalf("reused allocation = %+v, %v", marker, err)
	}
}

func TestNamedSeedRendering(t *testing.T) {
	network := testPrivateNetwork()
	static := agentNamedNetworkConfig("02:00:00:00:00:01", &network, "192.168.106.100/24")
	for _, want := range []string{"dhcp4: false", "192.168.106.100/24", "gateway4: \"192.168.106.1\"", "nameservers:", "192.168.106.1"} {
		if !strings.Contains(static, want) {
			t.Errorf("static seed lacks %q:\n%s", want, static)
		}
	}
	if strings.Contains(static, "dhcp-identifier") {
		t.Fatal("static seed contains a DHCP identifier")
	}
	bridged := networkhelper.Network{Mode: "bridged"}
	config := agentNamedNetworkConfig("02:00:00:00:00:01", &bridged, "")
	if !strings.Contains(config, "dhcp4: true") || !strings.Contains(config, "dhcp-identifier: mac") {
		t.Fatalf("bridged seed = %s", config)
	}
}

func TestNetworkHelperSocketOverride(t *testing.T) {
	t.Setenv("MACH_NETWORK_SOCKET", "/tmp/task-network.sock")
	if got := networkHelperSocketPath(); got != "/tmp/task-network.sock" {
		t.Fatalf("socket override = %q", got)
	}
	t.Setenv("MACH_NETWORK_SOCKET", "")
	if got := networkHelperSocketPath(); got == "" {
		t.Fatal("default socket path is empty")
	}
}
