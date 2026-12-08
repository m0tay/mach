//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/m0tay/mach/tests/e2e/harness"
)

// TestNamedNetworkRootHelper proves a named network on real vmnet through the
// root mach-networkd that nix-darwin runs. It is opt-in: set
// MACH_E2E_NETWORK_SOCKET to the helper socket (for example
// /var/run/mach-network/501/control.sock) and MACH_E2E_NETWORK to a shared
// network name. The run keeps its private state root; only the helper is shared,
// and its attachments end with the run's controller connection.
func TestNamedNetworkRootHelper(t *testing.T) {
	socket, network := os.Getenv("MACH_E2E_NETWORK_SOCKET"), os.Getenv("MACH_E2E_NETWORK")
	if socket == "" || network == "" {
		t.Skip("set MACH_E2E_NETWORK_SOCKET and MACH_E2E_NETWORK to test the root helper")
	}
	e := harness.Start(t, harness.NetworkHelperSocket(socket))
	harness.Covers("vm create", "vm restart", "vm inspect", "network ls")

	ls := e.MustMachctl("network", "ls")
	if !strings.Contains(ls.Stdout, network) || !strings.Contains(ls.Stdout, "healthy") {
		t.Fatalf("network ls:\n%s", ls.Stdout)
	}
	vm := e.VM("debian", harness.NamedNetwork(network))
	attachment := n6Network(t, e, vm)
	t.Logf("%s=%+v", vm, attachment)
	address, _, _ := strings.Cut(attachment.Address, "/")
	if address == "" || attachment.State != "attached" {
		t.Fatalf("attachment: %+v", attachment)
	}

	t.Run("guest-address", func(t *testing.T) {
		if result := e.Mach("-m", vm, "ip", "-4", "-o", "addr"); !strings.Contains(result.Stdout, address) {
			t.Fatalf("guest lacks %s:\n%s%s", address, result.Stdout, result.Stderr)
		}
	})

	t.Run("host-to-guest", func(t *testing.T) {
		out, err := exec.Command("/sbin/ping", "-c", "3", "-t", "10", address).CombinedOutput()
		if err != nil {
			t.Fatalf("host ping %s: %v\n%s", address, err, out)
		}
	})

	t.Run("guest-internet", func(t *testing.T) {
		result := e.Mach("-m", vm, "ping", "-c", "3", "-W", "3", "1.1.1.1")
		if result.Code != 0 {
			t.Fatalf("guest ping 1.1.1.1 over %s: exit %d\n%s%s", network, result.Code, result.Stdout, result.Stderr)
		}
	})

	t.Run("address-stable-across-restart", func(t *testing.T) {
		e.MustMachctl("vm", "restart", vm)
		if after := n6Network(t, e, vm); after.Address != attachment.Address || after.MAC != attachment.MAC {
			t.Fatalf("attachment changed across restart: %+v -> %+v", attachment, after)
		}
		out, err := exec.Command("/sbin/ping", "-c", "2", "-t", "10", address).CombinedOutput()
		if err != nil {
			t.Fatalf("host ping after restart: %v\n%s", err, out)
		}
	})
}
