//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"github.com/m0tay/mach/tests/e2e/harness"
)

// TestSmokeIsolatedVM proves the harness end to end: private controller,
// one isolated VM, a guest command through the portal, and cleanup.
func TestSmokeIsolatedVM(t *testing.T) {
	e := harness.Start(t)
	name := e.VM("debian")
	if got := e.Mach("-m", name, "uname", "-m"); got.Code != 0 || strings.TrimSpace(got.Stdout) != "aarch64" {
		t.Fatalf("uname: %+v", got)
	}
	e.MustMachctl("vm", "inspect", name)
}
