package control

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func p7TarSeed(t *testing.T, path, id, network string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	for name, data := range map[string][]byte{"mach-instance-id": []byte(id + "\n"), "network-config": []byte(network)} {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestP7SeedPureRendering(t *testing.T) {
	for _, test := range []struct {
		name, mac, want string
	}{
		{"empty", "", "version: 1\nconfig: []\n"},
		{"mac", "AA:BB:CC:DD:EE:FF", "dhcp-identifier: mac"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := agentNetworkConfig(test.mac)
			if !strings.Contains(got, test.want) {
				t.Fatalf("network config %q lacks %q", got, test.want)
			}
		})
	}
	for _, identity := range []guestIdentity{{name: "root", uid: 1, gid: 1}, {name: "ok", uid: 0, gid: 1}, {name: "ok", uid: 1, gid: 0}, {name: "bad name", uid: 1, gid: 1}} {
		if _, err := agentUserData("id", identity, false); err == nil {
			t.Fatalf("identity %+v accepted", identity)
		}
	}
	data, err := agentUserData("id", guestIdentity{name: "alice", uid: 501, gid: 20}, true)
	if err != nil || !bytes.Contains(data, []byte("RequiresMountsFor=/Users")) || !bytes.Contains(data, []byte("alice")) {
		t.Fatalf("shared user data: %v", err)
	}
	meta, err := agentMetadata("id", "host")
	if err != nil || !bytes.Contains(meta, []byte("instance-id: id")) {
		t.Fatalf("metadata: %v", err)
	}
	if got := seedStamp([]byte("agent")); !strings.HasPrefix(got, seedFormat+" ") || !strings.HasSuffix(got, "\n") {
		t.Fatalf("stamp %q", got)
	}
}

func TestP7SeedBuildAndRefresh(t *testing.T) {
	old := seedImageBuilder
	t.Cleanup(func() { seedImageBuilder = old })
	seedImageBuilder = func(_ context.Context, seed, _ string) error { return os.WriteFile(seed, make([]byte, 512), 0o600) }
	directory := t.TempDir()
	if err := createAgentSeed(t.Context(), directory, "machine", "host", []byte("agent"), usersShares(true), "00:11:22:33:44:55"); err != nil {
		t.Fatal(err)
	}
	p7TarSeed(t, filepath.Join(directory, "cidata.iso"), "machine", "version: 1\nconfig: []\n")
	for _, name := range []string{"cidata.iso", hostShareMarker, seedStampFile, managedDiskMarker} {
		if _, err := os.Stat(filepath.Join(directory, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
	if changed, err := refreshAgentSeed(t.Context(), directory, "machine", "host", []byte("new-agent")); err != nil || !changed {
		t.Fatalf("refresh: changed=%v err=%v", changed, err)
	}
	if changed, err := refreshAgentSeed(t.Context(), directory, "machine", "host", []byte("new-agent")); err != nil || changed {
		t.Fatalf("repeat refresh: changed=%v err=%v", changed, err)
	}
	bad := t.TempDir()
	p7TarSeed(t, filepath.Join(bad, "cidata.iso"), "other", "net")
	if _, err := refreshAgentSeed(t.Context(), bad, "machine", "host", []byte("agent")); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("identity mismatch: %v", err)
	}
}

func TestP7ImageAndConfigErrors(t *testing.T) {
	if _, err := ensurePreparedImage(t.Context(), t.TempDir(), "plan9"); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("unsupported image: %v", err)
	}
	for _, algorithm := range []string{"", "md5"} {
		if _, _, err := checksumHash(algorithm); err == nil {
			t.Fatalf("accepted algorithm %q", algorithm)
		}
	}
	if _, err := checksumForFile([]byte(strings.Repeat("0", 64)+"  disk.raw\n"), "disk.raw", 64); err == nil {
		t.Fatal("accepted wrong checksum size")
	}
	if _, err := checksumForFile([]byte(strings.Repeat("0", 64)+"  disk.raw\n"), "disk.raw", 32); err != nil {
		t.Fatal(err)
	}
	if got := fileSize(filepath.Join(t.TempDir(), "missing")); got != 0 {
		t.Fatalf("missing size=%d", got)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := patchConfig(root, "x", "y"); err == nil || !strings.Contains(err.Error(), "JSON object") {
		t.Fatalf("invalid json config: %v", err)
	}
	if code := status.Code(status.Error(codes.InvalidArgument, "x")); code != codes.InvalidArgument {
		t.Fatal(code)
	}
}
