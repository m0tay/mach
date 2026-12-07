package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestP13ConfigValidation(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "disk.raw")
	if err := os.WriteFile(good, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, disk, cpu, memory, want string }{
		{"cpu text", good, "x", "1", "CPU count"},
		{"cpu zero", good, "0", "1", "CPU count"},
		{"memory text", good, "1", "x", "memory MiB"},
		{"memory zero", good, "1", "0", "memory MiB"},
		{"memory overflow", good, "1", "18446744073709551615", "memory MiB"},
		{"missing disk", filepath.Join(root, "missing"), "1", "1", "inspect VM disk"},
		{"empty disk", filepath.Join(root, "empty"), "1", "1", "VM disk"},
		{"unaligned disk", filepath.Join(root, "unaligned"), "1", "1", "VM disk"},
		{"directory", root, "1", "1", "VM disk"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "empty disk" {
				if err := os.WriteFile(tc.disk, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "unaligned disk" {
				if err := os.WriteFile(tc.disk, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := ValidateConfiguration(tc.disk, tc.cpu, tc.memory)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
		})
	}
	called := false
	if err := withDiskOptions(good, "2", "3", func(path string, cpus, memory uint64) error {
		called = true
		if path != good || cpus != 2 || memory != 3<<20 {
			t.Fatalf("callback %q %d %d", path, cpus, memory)
		}
		return nil
	}); err != nil || !called {
		t.Fatalf("valid options: %v", err)
	}
}

func TestP13UnsupportedWorkerEntrypoints(t *testing.T) {
	root := t.TempDir()
	disk := filepath.Join(root, "disk.raw")
	if err := os.WriteFile(disk, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"boot":            BootSmoke(context.Background(), disk, "1", "1"),
		"agent empty":     CheckGuestAgent(context.Background(), disk, "1", "1", ""),
		"agent boot":      CheckGuestAgent(context.Background(), disk, "1", "1", "id"),
		"serve empty":     ServeGuestAgent(context.Background(), nil, disk, "1", "1", "id", false, false, false, "", "", false, nil, "", false),
		"serve boot":      ServeGuestAgent(context.Background(), nil, disk, "1", "1", "id", false, false, false, "", "", false, nil, "", false),
		"serve network":   ServeGuestAgent(context.Background(), nil, disk, "1", "1", "id", true, true, true, "10.20.30.0/24", "10.20.30.2", true, []string{"40000:80/tcp"}, "", true),
		"ephemeral":       BootEphemeralSmoke(context.Background(), disk, "1", "1", root),
		"ephemeral agent": ServeEphemeralGuest(context.Background(), nil, disk, "1", "1", root, "id", "", false),
	} {
		if err == nil {
			t.Fatalf("%s unexpectedly succeeded", name)
		}
	}
	if !IsAgentStartupTimeout(ErrAgentStartupTimeout) || IsAgentStartupTimeout(errors.New("other")) {
		t.Fatal("timeout classification")
	}
}

func TestP13ServeGuestArgumentBranches(t *testing.T) {
	root := t.TempDir()
	disk := filepath.Join(root, "disk.raw")
	if err := os.WriteFile(disk, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ServeGuestAgent(context.Background(), nil, disk, "1", "1", "id", false, false, false, "10.0.0.0/24", "", false, []string{"bad"}, "aa", false); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("network conflict: %v", err)
	}
	if err := ServeEphemeralGuest(context.Background(), nil, disk, "1", "1", root, "", "", false); err == nil || !strings.Contains(err.Error(), "expected template") {
		t.Fatalf("missing template: %v", err)
	}
}

func TestP13EphemeralDiskBranches(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "base")
	if err := os.WriteFile(source, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, scratch string
		clone         func(string, string) error
		want          string
	}{
		{"no scratch", "", nil, "explicit scratch"},
		{"missing source", root, nil, "no such file"},
		{"directory source", root, nil, "regular file"},
		{"clone error", root, func(string, string) error { return errors.New("clone failed") }, "clone ephemeral disk"},
		{"missing target", root, func(string, string) error { return nil }, "no such file"},
		{"wrong size", root, func(_, target string) error { return os.WriteFile(target, []byte("x"), 0o600) }, "matching the source size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := source
			if tc.name == "missing source" {
				src = filepath.Join(root, "missing")
			}
			if tc.name == "directory source" {
				src = root
			}
			err := withEphemeralDisk(src, tc.scratch, tc.clone, func(string) error { return nil })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
		})
	}
}
