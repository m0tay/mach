//go:build darwin

package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regression: seeds are built once at create time, so VMs created before a seed
// fix kept the old one (a 14 MB user-data re-parsed on every boot).
func TestRefreshAgentSeedRebuildsStaleSeedOnce(t *testing.T) {
	directory := t.TempDir()
	const id, network = "vm-refresh", "version: 2\nethernets: {}\n"
	if err := writeAgentSeed(t.Context(), directory, id, "debian", []byte("old agent"), usersShares(true), network); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, hostShareMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(directory, "cidata.iso")
	agent := []byte("new agent")

	rebuilt, err := refreshAgentSeed(t.Context(), directory, id, "debian", agent)
	if err != nil || !rebuilt {
		t.Fatalf("refresh = %v, %v; want a rebuild", rebuilt, err)
	}
	for name, want := range map[string]string{seedAgentFile: "new agent", "network-config": network, "mach-instance-id": id + "\n"} {
		if got, err := seedFile(t.Context(), seed, name); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	if userData, err := seedFile(t.Context(), seed, "user-data"); err != nil || !strings.Contains(string(userData), "/etc/systemd/system/Users.mount") {
		t.Fatalf("rebuilt user-data lost host sharing: %v", err)
	}
	if entries, _ := filepath.Glob(filepath.Join(directory, ".seed-refresh-*")); len(entries) != 0 {
		t.Fatalf("staging left behind: %v", entries)
	}

	if rebuilt, err := refreshAgentSeed(t.Context(), directory, id, "debian", agent); err != nil || rebuilt {
		t.Fatalf("second refresh = %v, %v; want no rebuild", rebuilt, err)
	}
	if rebuilt, err := refreshAgentSeed(t.Context(), directory, id, "debian", []byte("newer agent")); err != nil || !rebuilt {
		t.Fatalf("agent change = %v, %v; want a rebuild", rebuilt, err)
	}
}

func TestRefreshAgentSeedRefusesForeignSeed(t *testing.T) {
	directory := t.TempDir()
	if err := writeAgentSeed(t.Context(), directory, "other-vm", "debian", []byte("agent"), nil, "version: 1\nconfig: []\n"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(directory, "cidata.iso"))
	if rebuilt, err := refreshAgentSeed(t.Context(), directory, "vm-1", "debian", []byte("agent")); err == nil || rebuilt {
		t.Fatalf("refresh of a foreign seed = %v, %v; want an error", rebuilt, err)
	}
	after, _ := os.ReadFile(filepath.Join(directory, "cidata.iso"))
	if string(before) != string(after) {
		t.Fatal("foreign seed was rewritten")
	}
}
