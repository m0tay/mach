//go:build e2e

package e2e

import (
	"os"
	"testing"

	"github.com/m0tay/mach/tests/e2e/harness"
)

func TestMain(m *testing.M) { os.Exit(m.Run()) }

func TestHarnessRequiresMachE2E(t *testing.T) {
	t.Setenv("MACH_E2E", "")
	t.Run("start-is-skipped", func(t *testing.T) { harness.Start(t) })
}
