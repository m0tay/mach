package worker

import (
	"testing"
	"time"
)

func TestAgentStartupTimeout(t *testing.T) {
	if got := (bootOptions{}).startupTimeout(); got != preparedAgentStartupTimeout {
		t.Fatalf("prepared fixture timeout = %s, want %s", got, preparedAgentStartupTimeout)
	}
	if got := (bootOptions{agentStartupTimeout: managedAgentStartupTimeout}).startupTimeout(); got != managedAgentStartupTimeout {
		t.Fatalf("managed fixture timeout = %s, want %s", got, managedAgentStartupTimeout)
	}
	override := 17 * time.Second
	if got := (bootOptions{agentStartupTimeout: override}).startupTimeout(); got != override {
		t.Fatalf("explicit timeout = %s, want %s", got, override)
	}
}
