package worker

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type u11ErrorWriter struct{}

func (u11ErrorWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestU11DiskOptionsValidation(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(disk, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, cpu, memory, disk string
		want                    string
	}{
		{"cpu zero", "0", "1", disk, "CPU"},
		{"cpu text", "x", "1", disk, "CPU"},
		{"memory zero", "1", "0", disk, "memory"},
		{"memory text", "1", "x", disk, "memory"},
		{"missing", "1", "1", filepath.Join(t.TempDir(), "missing"), "inspect VM disk"},
		{"unaligned", "1", "1", func() string {
			p := filepath.Join(t.TempDir(), "bad")
			_ = os.WriteFile(p, []byte("x"), 0o600)
			return p
		}(), "aligned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := withDiskOptions(tc.disk, tc.cpu, tc.memory, func(string, uint64, uint64) error { t.Fatal("invalid options reached callback"); return nil }); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
	var gotPath string
	var gotCPU, gotMemory uint64
	if err := withDiskOptions(disk, "2", "3", func(path string, cpu, memory uint64) error {
		gotPath, gotCPU, gotMemory = path, cpu, memory
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if gotPath != disk || gotCPU != 2 || gotMemory != 3<<20 {
		t.Fatalf("callback values = %q %d %d", gotPath, gotCPU, gotMemory)
	}
}

func TestU11ConsoleAndEFIErrorPaths(t *testing.T) {
	if _, err := (&boundedLog{w: u11ErrorWriter{}, limit: 3}).Write([]byte("abcd")); err != nil {
		t.Fatalf("bounded log masked writer error: %v", err)
	}
	if got := tailLines(filepath.Join(t.TempDir(), "missing"), 2); got != "" {
		t.Fatalf("missing tail = %q", got)
	}
	if err := rotateConsoleLog(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(t.TempDir(), "efi_vars.bin"), []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "efi_vars.bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := prepareEFIVariables(filepath.Join(dir, "disk.raw"), true); err == nil {
		t.Fatal("accepted EFI directory")
	}
	if err := os.WriteFile(filepath.Join(dir, "disk.raw"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := withEphemeralDisk(filepath.Join(dir, "disk.raw"), filepath.Join(dir, "missing"), os.Link, func(string) error { return nil }); err == nil {
		t.Fatal("accepted missing scratch directory")
	}
	if err := withEphemeralDisk(filepath.Join(dir, "disk.raw"), dir, func(_, _ string) error { return errors.New("clone failed") }, func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "clone ephemeral disk") {
		t.Fatalf("clone error = %v", err)
	}
	var out bytes.Buffer
	if err := withConsoleTail(errors.New("boot failed"), filepath.Join(t.TempDir(), "missing")); err == nil || out.String() != "" {
		t.Fatalf("console tail = %v", err)
	}
}

func TestU11NetworkValidationBranches(t *testing.T) {
	if _, err := parseNetwork("192.168.1.0/24", "192.168.1.1"); err == nil {
		t.Fatal("accepted host address")
	}
	if _, err := managedNetwork("bad", "bad", "id"); err == nil {
		t.Fatal("accepted invalid managed network")
	}
	if _, err := parsePortForwards(make([]string, 33)); err == nil {
		t.Fatal("accepted too many forwards")
	}
	if _, err := parsePortForwards([]string{"1:2/tcp", "1:3/tcp"}); err == nil {
		t.Fatal("accepted duplicate forwards")
	}
	if _, err := GuestNATMAC(strings.Repeat("x", 129)); err == nil {
		t.Fatal("accepted long identity")
	}
}
