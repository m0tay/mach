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
