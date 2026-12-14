package guest

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuestPathNixOS(t *testing.T) {
	identity := &user.User{Username: "dev", HomeDir: "/home/dev"}
	old := nixosSystemPath
	t.Cleanup(func() { nixosSystemPath = old })

	nixosSystemPath = filepath.Join(t.TempDir(), "missing")
	if got := guestPath(identity); got != fhsPath {
		t.Fatalf("non-NixOS PATH = %q", got)
	}

	nixosSystemPath = t.TempDir()
	got := guestPath(identity)
	for _, want := range []string{"/run/wrappers/bin", "/etc/profiles/per-user/dev/bin", nixosSystemPath, "/usr/bin"} {
		if !strings.Contains(got, want) {
			t.Fatalf("NixOS PATH %q lacks %q", got, want)
		}
	}
	if !strings.HasPrefix(got, "/run/wrappers/bin:") {
		t.Fatalf("setuid wrappers must come first: %q", got)
	}
}

func TestLookGuestPath(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(second, "tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, "data"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	path := first + ":" + second
	if got := lookGuestPath("tool", path); got != filepath.Join(second, "tool") {
		t.Fatalf("tool resolved to %q", got)
	}
	if got := lookGuestPath("data", path); got != "data" {
		t.Fatalf("non-executable resolved to %q", got)
	}
	if got := lookGuestPath("/bin/sh", path); got != "/bin/sh" {
		t.Fatalf("absolute name changed to %q", got)
	}
}

func TestSystemctlPathPrefersExisting(t *testing.T) {
	directory := t.TempDir()
	present := filepath.Join(directory, "systemctl")
	if err := os.WriteFile(present, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	old := systemctlCandidates
	t.Cleanup(func() { systemctlCandidates = old })
	systemctlCandidates = []string{filepath.Join(directory, "missing"), present}
	if got := systemctlPath(); got != present {
		t.Fatalf("systemctlPath() = %q, want %q", got, present)
	}
	systemctlCandidates = []string{filepath.Join(directory, "missing")}
	if got := systemctlPath(); got != "/usr/bin/systemctl" {
		t.Fatalf("fallback = %q", got)
	}
}

func TestGuestTermFallsBackWhenGuestLacksEntry(t *testing.T) {
	home := t.TempDir()
	identity := &user.User{Username: "dev", HomeDir: home}
	system := t.TempDir()
	old := terminfoDirectories
	t.Cleanup(func() { terminfoDirectories = old })
	terminfoDirectories = []string{system}
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Without a fallback entry, the host value is kept.
	if got := guestTerm("xterm-rex", identity); got != "xterm-rex" {
		t.Fatalf("no fallback available: got %q", got)
	}
	write(filepath.Join(system, "x", "xterm-256color"))
	if got := guestTerm("xterm-rex", identity); got != fallbackTerm {
		t.Fatalf("unknown TERM: got %q", got)
	}
	if got := guestTerm("xterm-256color", identity); got != "xterm-256color" {
		t.Fatalf("known TERM changed to %q", got)
	}
	// Hexadecimal layout (macOS-style) in the user's own ~/.terminfo.
	write(filepath.Join(home, ".terminfo", "78", "xterm-rex"))
	if got := guestTerm("xterm-rex", identity); got != "xterm-rex" {
		t.Fatalf("user terminfo ignored: got %q", got)
	}
	for _, odd := range []string{"", "../x", "a/b"} {
		if got := guestTerm(odd, identity); got != odd {
			t.Fatalf("guestTerm(%q) = %q", odd, got)
		}
	}
}
