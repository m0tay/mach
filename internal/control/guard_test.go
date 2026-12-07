package control

import "testing"

func TestGuardTripwireIsInstalled(t *testing.T) {
	if launchctlCommand == nil {
		t.Fatal("launchctl tripwire is not installed")
	}
}
