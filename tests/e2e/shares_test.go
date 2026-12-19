//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/m0tay/mach/tests/e2e/harness"
)

type e2Share struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only"`
}

func e2MustShares(t *testing.T, result harness.Result) []e2Share {
	t.Helper()
	e2MustCode(t, result, 0)
	var response struct {
		Machine struct {
			Shares []e2Share `json:"shares"`
		} `json:"machine"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &response); err != nil {
		t.Fatalf("decode vm inspect --json: %v\n%s", err, result.Stdout)
	}
	return response.Machine.Shares
}

// TestE2HostShares proves per-path shares end to end: the guest mounts each
// share at its host path, the host enforces read-only, unshared host paths
// stay invisible, a deleted share is skipped without blocking boot, and
// clone and import keep or set the shares.
func TestE2HostShares(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm create", "vm inspect", "vm stop", "vm start", "vm clone", "vm export", "vm import")

	host := t.TempDir()
	readOnly := filepath.Join(host, "read only")
	writable := filepath.Join(host, "rw")
	gone := filepath.Join(host, "gone")
	unshared := filepath.Join(host, "unshared")
	for _, dir := range []string{readOnly, writable, gone, unshared} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(readOnly, "file"), []byte("from-host\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, args := range map[string][]string{
		"relative": {"--share", "src"},
		"reserved": {"--share", "/etc"},
		"missing":  {"--share", filepath.Join(host, "nope")},
		"nested":   {"--share", host, "--share", writable},
		"isolated": {"--isolated", "--share", writable},
	} {
		result := e.Machctl(append([]string{"vm", "create", "debian", "--name", e.Name("bad")}, args...)...)
		if result.Code == 0 {
			t.Fatalf("%s share accepted: %+v", name, result)
		}
	}

	name := e.VM("debian", harness.Shares(readOnly+":ro", writable, gone))
	want := []e2Share{{Path: readOnly, ReadOnly: true}, {Path: writable}, {Path: gone}}
	if got := e2MustShares(t, e.Machctl("vm", "inspect", name, "--json")); !slices.Equal(got, want) {
		t.Fatalf("shares = %+v, want %+v", got, want)
	}

	if result := e.Mach("-m", name, "cat", filepath.Join(readOnly, "file")); result.Code != 0 || result.Stdout != "from-host\n" {
		t.Fatalf("read-only share read: %+v", result)
	}
	if result := e.Mach("-m", name, "-u", "root", "touch", filepath.Join(readOnly, "guest")); result.Code == 0 {
		t.Fatal("guest wrote to a read-only share")
	}
	// A guest remount only flips the guest's flag; the host still refuses.
	remount := e.Mach("-m", name, "-u", "root", "sh", "-c", `mount -o remount,rw "$1" && touch "$1/guest"`, "sh", readOnly)
	if remount.Code == 0 {
		t.Fatal("guest wrote to a read-only share after remount,rw")
	}
	if _, err := os.Stat(filepath.Join(readOnly, "guest")); !os.IsNotExist(err) {
		t.Fatalf("read-only share changed on the host: %v", err)
	}
	if result := e.Mach("-m", name, "sh", "-c", `echo from-guest > "$1/out"`, "sh", writable); result.Code != 0 {
		t.Fatalf("writable share write: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(writable, "out")); err != nil || string(data) != "from-guest\n" {
		t.Fatalf("guest write did not reach the host: %q, %v", data, err)
	}
	if result := e.Mach("-m", name, "test", "-e", unshared); result.Code == 0 {
		t.Fatal("an unshared host path is visible in the guest")
	}

	// A share whose host directory is gone is skipped; the VM still boots.
	e2MustCode(t, e.Machctl("vm", "stop", name), 0)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	e2MustCode(t, e.Machctl("vm", "start", name), 0)
	e2MustContain(t, e.Machctl("vm", "inspect", name), gone+" (rw, missing)")
	mounts := e.Mach("-m", name, "findmnt", "-n", "-o", "TARGET", "-t", "virtiofs")
	e2MustCode(t, mounts, 0)
	for _, path := range []string{readOnly, writable} {
		if !strings.Contains(mounts.Stdout, path) {
			t.Fatalf("%s not mounted after restart:\n%s", path, mounts.Stdout)
		}
	}

	e2MustCode(t, e.Machctl("vm", "stop", name), 0)
	clone := e.Name("clone")
	e2MustCode(t, e.Machctl("vm", "clone", name, clone), 0)
	e2CleanupVM(t, e, clone)
	if got := e2MustShares(t, e.Machctl("vm", "inspect", clone, "--json")); !slices.Equal(got, want) {
		t.Fatalf("clone shares = %+v, want %+v", got, want)
	}

	exportPath := filepath.Join(t.TempDir(), e.Name("disk.raw"))
	e2MustCode(t, e.Machctl("vm", "export", name, exportPath), 0)
	imported := e.Name("imported")
	e2MustCode(t, e.Machctl("vm", "import", exportPath, imported, "--share", writable+":ro"), 0)
	e2CleanupVM(t, e, imported)
	if got := e2MustShares(t, e.Machctl("vm", "inspect", imported, "--json")); !slices.Equal(got, []e2Share{{Path: writable, ReadOnly: true}}) {
		t.Fatalf("imported shares = %+v", got)
	}
}
