//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/tests/e2e/harness"
)

// TestNATAddressingFacts records what VZ NAT gives today: whether a VM keeps
// its address across a VM restart (asserted) and whether two NAT VMs reach
// each other (logged).
// docs/design/NETWORKING.md depends on these answers.
func TestNATAddressingFacts(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm create", "vm restart", "vm inspect")
	a := e.VM("debian", harness.SharedUsers())
	b := e.VM("debian", harness.SharedUsers())
	for _, name := range []string{a, b} {
		e.Eventually(10*time.Minute, func() error { return r1GuestReady(e, name) })
	}
	ipA, ipB := n1IP(t, e, a), n1IP(t, e, b)
	t.Logf("NAT addresses: %s=%s %s=%s", a, ipA, b, ipB)

	t.Run("vm-to-vm", func(t *testing.T) {
		if e.Mach("-m", a, "sh", "-c", "command -v ping").Code != 0 {
			t.Skip("ping is not installed in the guest image")
		}
		result := e.Mach("-m", a, "ping", "-c", "2", "-W", "2", ipB)
		t.Logf("ping %s -> %s: exit %d\n%s%s", a, b, result.Code, result.Stdout, result.Stderr)
		// Measured 2026-12-08: VZ NAT guests do not reach each other (100%
		// loss). Record the fact; a named network is what provides it.
		if result.Code == 0 {
			t.Logf("NAT VMs now reach each other; update docs/design/NETWORKING.md")
		}
	})

	t.Run("address-stable-across-vm-restart", func(t *testing.T) {
		if result := e.Machctl("vm", "restart", a); result.Code != 0 {
			t.Fatalf("vm restart %s: %+v", a, result)
		}
		var after string
		e.Eventually(10*time.Minute, func() error {
			if err := r1GuestReady(e, a); err != nil {
				return err
			}
			after = n1IP(t, e, a)
			if after == "" {
				return fmt.Errorf("%s has no address yet", a)
			}
			return nil
		})
		t.Logf("%s address before=%s after=%s", a, ipA, after)
		if after != ipA {
			t.Errorf("NAT address changed across VM restart: %s -> %s", ipA, after)
		}
	})
}

func n1IP(t *testing.T, e *harness.Env, name string) string {
	t.Helper()
	result := e.Machctl("vm", "inspect", name, "--json")
	if result.Code != 0 {
		t.Fatalf("vm inspect %s: %+v", name, result)
	}
	var response struct {
		Machine struct {
			IP string `json:"ip_address"`
		} `json:"machine"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &response); err != nil {
		t.Fatalf("decode inspect: %v", err)
	}
	return strings.TrimSpace(response.Machine.IP)
}
