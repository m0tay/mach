package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestThemeSemanticMarkers(t *testing.T) {
	plain := NewTheme(Capabilities{})
	for state, want := range map[string]string{
		"running": "[ok]", "starting": "[~]", "stopped": "[off]", "failed": "[!]",
	} {
		if got := plain.StateMarker(state); got != want {
			t.Errorf("plain marker for %s = %q, want %q", state, got, want)
		}
		if !strings.HasPrefix(plain.State(state), want+" ") {
			t.Errorf("plain state for %s = %q", state, plain.State(state))
		}
	}

	color := NewTheme(Capabilities{Color: true, Unicode: true, Motion: true})
	if got := color.StateMarker("running"); got == "[ok]" || !strings.Contains(ansi.Strip(got), "●") {
		t.Fatalf("colour marker = %q", got)
	}
	dumb := NewTheme(Capabilities{Dumb: true})
	if !dumb.ASCII() || dumb.StateMarker("stopped") != "[off]" {
		t.Fatalf("dumb theme = %#v", dumb)
	}
}

func TestPlainThemeNeverEmitsEscapeBytes(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	plain := NewTheme(DetectCapabilities())
	got := plain.Bold(plain.Accent(plain.State("failed")))
	if strings.ContainsRune(got, '\x1b') {
		t.Fatalf("plain theme emitted escape bytes: %q", got)
	}
	if !plain.Plain() {
		t.Fatal("NO_COLOR did not select a plain theme")
	}
}
