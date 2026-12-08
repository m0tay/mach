//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/m0tay/mach/tests/e2e/harness"
)

// TestRestoreAfterControllerRestart proves a controller restart brings back
// the VMs that were running, leaves stopped ones stopped, and honours
// restore_vms=false.
func TestRestoreAfterControllerRestart(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm create", "vm stop", "vm inspect", "config set", "config get")
	running := e.VM("debian")
	stopped := e.VM("debian")
	for _, name := range []string{running, stopped} {
		e.Eventually(10*time.Minute, func() error { return r1GuestReady(e, name) })
	}
	if result := e.Machctl("vm", "stop", stopped); result.Code != 0 {
		t.Fatalf("vm stop %s: %+v", stopped, result)
	}
	e.Eventually(2*time.Minute, func() error { return r1State(e, stopped, "stopped") })

	e.RestartController()
	// Only vm inspect here: mach -m would start the VM itself and hide a
	// missing restore.
	e.Eventually(10*time.Minute, func() error { return r1State(e, running, "running") })
	e.Eventually(5*time.Minute, func() error { return r1GuestReady(e, running) })
	if err := r1State(e, stopped, "stopped"); err != nil {
		t.Fatalf("a VM stopped before the restart came back: %v", err)
	}

	if result := e.Machctl("config", "set", "restore_vms", "false"); result.Code != 0 {
		t.Fatalf("config set restore_vms false: %+v", result)
	}
	if result := e.Machctl("config", "get", "restore_vms"); result.Code != 0 || result.Stdout != "false\n" {
		t.Fatalf("config get restore_vms: %+v", result)
	}
	e.RestartController()
	// Give a restore, if any, time to begin before asserting it did not.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if err := r1State(e, running, "stopped"); err != nil {
			t.Fatalf("restore_vms=false still restored %s: %v", running, err)
		}
		time.Sleep(2 * time.Second)
	}
}

func r1GuestReady(e *harness.Env, name string) error {
	if result := e.Mach("-m", name, "true"); result.Code != 0 {
		return fmt.Errorf("guest %s not ready: %d %s", name, result.Code, result.Stderr)
	}
	return nil
}

func r1State(e *harness.Env, name, want string) error {
	result := e.Machctl("vm", "inspect", name)
	if result.Code != 0 || !e3Field(result.Stdout, "state", want) {
		return fmt.Errorf("%s is not %s: %+v", name, want, result)
	}
	return nil
}
