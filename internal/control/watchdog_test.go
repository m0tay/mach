package control

import (
	"strings"
	"testing"
)

func TestEnvironmentWithReplacesInheritedValue(t *testing.T) {
	t.Setenv("MACH_HOME", "/wrong")
	environment := environmentWith("MACH_HOME", "/expected")
	count := 0
	for _, entry := range environment {
		if strings.HasPrefix(entry, "MACH_HOME=") {
			count++
			if entry != "MACH_HOME=/expected" {
				t.Fatalf("unexpected MACH_HOME: %q", entry)
			}
		}
	}
	if count != 1 {
		t.Fatalf("MACH_HOME entries = %d, want 1", count)
	}
}
