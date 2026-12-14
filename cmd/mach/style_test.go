package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestStyledHumanOutput(t *testing.T) {
	style := styler{on: true}
	help := adminUsageFor(style)
	if !strings.Contains(help, "\x1b[1mvm\x1b[0m") || !strings.Contains(help, "\x1b[36mmachctl vm create [DISTRO] [flags]\x1b[0m") {
		t.Fatalf("styled help = %q", help)
	}
	if got, want := style.ErrorPrefix(), "\x1b[1;31mError:\x1b[0m"; got != want {
		t.Fatalf("error prefix = %q, want %q", got, want)
	}
	var errOut bytes.Buffer
	printErrorFor(&errOut, style, "bad input")
	if got, want := errOut.String(), "\x1b[1;31mError:\x1b[0m bad input\n"; got != want {
		t.Fatalf("styled error = %q, want %q", got, want)
	}
	errOut.Reset()
	printErrorFor(&errOut, styler{}, "bad input")
	if got, want := errOut.String(), "bad input\n"; got != want {
		t.Fatalf("plain error = %q, want %q", got, want)
	}
	var out bytes.Buffer
	if err := tableFor(&out, []string{"NAME", "STATE"}, [][]string{{"debian", "running"}, {"ubuntu", "stopped"}, {"broken", "failed"}}, style); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\x1b[32mrunning\x1b[0m", "\x1b[2mstopped\x1b[0m", "\x1b[31mfailed\x1b[0m"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("styled table missing %q: %q", want, out.String())
		}
	}
	out.Reset()
	if err := tableFor(&out, []string{"CHECK", "RESULT"}, [][]string{{"disk", "ok"}, {"dns", "warn"}, {"socket", "off"}}, style); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\x1b[32mok\x1b[0m", "\x1b[33mwarn\x1b[0m", "\x1b[2moff\x1b[0m"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("styled result missing %q: %q", want, out.String())
		}
	}
}

func TestNoColorDisablesStyling(t *testing.T) {
	original := terminalIsTerminal
	terminalIsTerminal = func(int) bool { return true }
	t.Cleanup(func() { terminalIsTerminal = original })
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	if styleFor(os.Stdout, false).on {
		t.Fatal("NO_COLOR did not disable styling")
	}
	if styleFor(os.Stdout, true).on {
		t.Fatal("--json did not disable styling")
	}
}
