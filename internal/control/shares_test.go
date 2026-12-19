package control

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestCheckHostSharesRejectsBadShapes(t *testing.T) {
	many := make([]HostShare, maxHostShares+1)
	for i := range many {
		many[i] = HostShare{Path: "/s" + strings.Repeat("x", i+1)}
	}
	for name, shares := range map[string][]HostShare{
		"relative":  {{Path: "src"}},
		"empty":     {{Path: ""}},
		"root":      {{Path: "/"}},
		"unclean":   {{Path: "/a/../b"}},
		"duplicate": {{Path: "/a"}, {Path: "/a", ReadOnly: true}},
		"nested":    {{Path: "/Users"}, {Path: "/Users/me/.dotfiles", ReadOnly: true}},
		"parent":    {{Path: "/Users/me/src"}, {Path: "/Users/me"}},
		"too many":  many,
	} {
		if err := checkHostShares(shares); err == nil {
			t.Errorf("%s: %+v accepted", name, shares)
		}
	}
	if err := checkHostShares([]HostShare{{Path: "/Users/me/src"}, {Path: "/Users/me/src2", ReadOnly: true}}); err != nil {
		t.Fatalf("sibling shares rejected: %v", err)
	}
}

func TestRequestedHostShares(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := requestedHostShares(true, []*api.HostShare{{Path: "/Users"}, {Path: dir, ReadOnly: true}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []HostShare{{Path: "/Users"}, {Path: dir, ReadOnly: true}}; !slices.Equal(got, want) {
		t.Fatalf("shares = %+v, want %+v (--share /Users repeats --share-users)", got, want)
	}
	if got, err := requestedHostShares(false, nil); err != nil || got != nil {
		t.Fatalf("no shares = %+v, %v", got, err)
	}
	for name, test := range map[string]struct {
		users bool
		share *api.HostShare
	}{
		"missing":          {share: &api.HostShare{Path: filepath.Join(dir, "missing")}},
		"file":             {share: &api.HostShare{Path: file}},
		"users ro and rw":  {users: true, share: &api.HostShare{Path: "/Users", ReadOnly: true}},
		"nested in /Users": {users: true, share: &api.HostShare{Path: dir}},
	} {
		if name == "nested in /Users" && !strings.HasPrefix(dir, "/Users/") {
			continue
		}
		if _, err := requestedHostShares(test.users, []*api.HostShare{test.share}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestHostShareStateRoundTripAndLegacyMarker(t *testing.T) {
	users := t.TempDir()
	if err := writeHostShares(users, usersShares(true)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{hostSharesFile, hostShareMarker} {
		if _, err := os.Stat(filepath.Join(users, name)); err != nil {
			t.Fatalf("/Users-only VM lacks %s: %v", name, err)
		}
	}
	mixed := t.TempDir()
	want := []HostShare{{Path: "/Users/me/src"}, {Path: "/opt/data", ReadOnly: true}}
	if err := writeHostShares(mixed, want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mixed, hostShareMarker)); !os.IsNotExist(err) {
		t.Fatalf("mixed shares wrote the legacy marker: %v", err)
	}
	if got, err := ReadHostShares(mixed); err != nil || !slices.Equal(got, want) {
		t.Fatalf("read = %+v, %v", got, err)
	}

	legacy := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacy, hostShareMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadHostShares(legacy); err != nil || !isUsersOnly(got) {
		t.Fatalf("legacy marker = %+v, %v", got, err)
	}
	if got, err := ReadHostShares(t.TempDir()); err != nil || got != nil {
		t.Fatalf("unshared = %+v, %v", got, err)
	}
	none := t.TempDir()
	if err := writeHostShares(none, nil); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(none); len(entries) != 0 {
		t.Fatalf("unshared VM wrote %v", entries)
	}

	for name, content := range map[string]string{"corrupt": "{", "invalid": `[{"path":"rel"}]`} {
		bad := t.TempDir()
		if err := os.WriteFile(filepath.Join(bad, hostSharesFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadHostShares(bad); err == nil {
			t.Errorf("%s %s accepted", name, hostSharesFile)
		}
	}
}

func TestCreateMachineWithShares(t *testing.T) {
	host := t.TempDir()
	s, capture := shareOptInServer(t)
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{
		Name: "ro", Distro: "share-test", Shares: []*api.HostShare{{Path: host, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(s.root, "machines", "ro")
	if got, err := ReadHostShares(directory); err != nil || !slices.Equal(got, []HostShare{{Path: host, ReadOnly: true}}) {
		t.Fatalf("recorded shares = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(directory, hostShareMarker)); !os.IsNotExist(err) {
		t.Fatalf("read-only share wrote the /Users marker: %v", err)
	}
	if strings.Contains(string(capture.userData), "Users.mount") {
		t.Fatal("seed mounts /Users for a VM that does not share it")
	}
	machine, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "ro"})
	if err != nil || len(machine.GetMachine().GetShares()) != 1 || !machine.GetMachine().GetShares()[0].GetReadOnly() {
		t.Fatalf("GetMachine shares = %v, %v", machine.GetMachine().GetShares(), err)
	}

	for name, req := range map[string]*api.CreateMachineRequest{
		"isolated": {Name: "iso", Distro: "share-test", Isolated: true, Shares: []*api.HostShare{{Path: host}}},
		"missing":  {Name: "missing", Distro: "share-test", Shares: []*api.HostShare{{Path: filepath.Join(host, "nope")}}},
	} {
		if _, err := s.CreateMachine(t.Context(), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
		if _, err := os.Stat(filepath.Join(s.root, "machines", req.GetName())); !os.IsNotExist(err) {
			t.Errorf("%s: rejected create left a machine directory: %v", name, err)
		}
	}
}

func TestHostShareArgs(t *testing.T) {
	directory := t.TempDir()
	if args, err := hostShareArgs(directory); err != nil || args != nil {
		t.Fatalf("unshared args = %v, %v", args, err)
	}
	if err := writeHostShares(directory, []HostShare{{Path: "/Users/me/src"}, {Path: "/opt/data", ReadOnly: true}}); err != nil {
		t.Fatal(err)
	}
	args, err := hostShareArgs(directory)
	if want := []string{"--share", "rw:/Users/me/src", "--share", "ro:/opt/data"}; err != nil || !slices.Equal(args, want) {
		t.Fatalf("args = %v, %v; want %v", args, err, want)
	}
}

func TestShareTableAndReservedPaths(t *testing.T) {
	got := string(shareTable([]HostShare{{Path: "/Users/me/my src", ReadOnly: true}, {Path: "/Users"}}))
	if want := "mach_share_1 ro /Users/me/my src\nmach_share rw /Users\n"; got != want {
		t.Fatalf("table = %q, want %q", got, want)
	}
	for _, path := range []string{"/etc", "/nix/store", "/tmp", "/home/me", "/usr/local", "/a\nb", "/a\tb", "/trailing "} {
		if err := checkHostShares([]HostShare{{Path: path}}); err == nil {
			t.Errorf("share %q accepted", path)
		}
	}
	for _, path := range []string{"/Users/me/etc", "/opt/src", "/Volumes/data", "/private/tmp/x", "/nixos"} {
		if err := checkHostShares([]HostShare{{Path: path}}); err != nil {
			t.Errorf("share %q rejected: %v", path, err)
		}
	}
}

func TestSeedCarriesShareTable(t *testing.T) {
	previous := seedImageBuilder
	t.Cleanup(func() { seedImageBuilder = previous })
	var table []byte
	var tableErr error
	seedImageBuilder = func(_ context.Context, seed, source string) error {
		table, tableErr = os.ReadFile(filepath.Join(source, shareTableFile))
		return os.WriteFile(seed, make([]byte, 512), 0o600)
	}
	directory := t.TempDir()
	if err := createAgentSeed(t.Context(), directory, "id", "name", []byte("agent"), []HostShare{{Path: "/opt/src", ReadOnly: true}}, ""); err != nil {
		t.Fatal(err)
	}
	if tableErr != nil || string(table) != "mach_share_1 ro /opt/src\n" {
		t.Fatalf("seed table = %q, %v", table, tableErr)
	}
	if err := createAgentSeed(t.Context(), t.TempDir(), "id", "name", []byte("agent"), nil, ""); err != nil {
		t.Fatal(err)
	}
	if !os.IsNotExist(tableErr) {
		t.Fatalf("unshared seed has a share table: %q, %v", table, tableErr)
	}
	if !strings.Contains(launchGuestAgent, `"$mountpoint/mach-shares"`) {
		t.Fatal("cloud-init launcher does not mount the share table")
	}
}
