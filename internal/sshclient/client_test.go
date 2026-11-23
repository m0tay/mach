package sshclient

import (
	"context"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixtureClient(t *testing.T) *Client {
	t.Helper()
	root := t.TempDir()
	ssh := filepath.Join(root, "ssh")
	if err := os.Mkdir(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ssh, "id_ed25519"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := New(Config{StateRoot: root, MachineID: "fixture-123", Host: netip.MustParseAddr("192.0.2.10"), User: "debian", ConnectTimeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestArgsUseOnlyDedicatedMachIdentity(t *testing.T) {
	client := fixtureClient(t)
	if _, err := client.Args(TrustPinned); err == nil {
		t.Fatal("strict mode accepted a missing host-key pin")
	}
	args, err := client.Args(TrustNew)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, required := range []string{"-F /dev/null", "BatchMode=yes", "IdentitiesOnly=yes", "IdentityAgent=none", "ForwardAgent=no", "StrictHostKeyChecking=accept-new", "HostKeyAlias=mach-fixture-123", "/ssh/id_ed25519", "debian@192.0.2.10"} {
		if !strings.Contains(joined, required) {
			t.Errorf("missing %q in %s", required, joined)
		}
	}
	for _, forbidden := range []string{"SSH_AUTH_SOCK", "StrictHostKeyChecking=no", "UserKnownHostsFile=/dev/null", " -A "} {
		if strings.Contains(" "+joined+" ", forbidden) {
			t.Errorf("unsafe SSH option %q in %s", forbidden, joined)
		}
	}
	knownHosts := filepath.Join(client.config.StateRoot, "ssh", "known_hosts")
	info, err := os.Lstat(knownHosts)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private host-key pin file = %v, %v", info, err)
	}
	args, err = client.Args(TrustPinned)
	if err != nil || !slices.Contains(args, "StrictHostKeyChecking=yes") {
		t.Fatalf("strict args: %v, %v", args, err)
	}
}

func TestRunQuotesArgumentsAndCapsDiagnostics(t *testing.T) {
	client := fixtureClient(t)
	client.run = func(_ context.Context, name string, args []string, input io.Reader) ([]byte, []byte, error) {
		if name != "/usr/bin/ssh" || input != nil {
			t.Fatalf("unexpected invocation: %s, %v", name, input)
		}
		command := args[len(args)-1]
		if command != `exec 'printf' '%s' 'a'"'"'b; touch /tmp/no'` {
			t.Fatalf("unsafe command: %s", command)
		}
		return []byte("ok"), nil, nil
	}
	output, err := client.Run(t.Context(), TrustNew, "printf", "%s", "a'b; touch /tmp/no")
	if err != nil || string(output) != "ok" {
		t.Fatalf("run: %q, %v", output, err)
	}
	var buffer limitedBuffer
	_, _ = buffer.Write([]byte(strings.Repeat("x", maxDiagnostic+100)))
	if len(buffer.Bytes()) > maxDiagnostic+32 || !strings.HasSuffix(string(buffer.Bytes()), "[output truncated]") {
		t.Fatalf("diagnostic cap failed: %d", len(buffer.Bytes()))
	}
}

func TestRejectsSymlinkAndLooseIdentity(t *testing.T) {
	for _, setup := range []func(string) error{
		func(path string) error { return os.Symlink("missing", path) },
		func(path string) error { return os.WriteFile(path, []byte("private"), 0o644) },
	} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "ssh"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := setup(filepath.Join(root, "ssh", "id_ed25519")); err != nil {
			t.Fatal(err)
		}
		_, err := New(Config{StateRoot: root, MachineID: "fixture", Host: netip.MustParseAddr("192.0.2.1"), User: "root", ConnectTimeout: time.Second})
		if err == nil {
			t.Fatal("accepted unsafe identity")
		}
	}
}

func TestWriteFileStreamsAndVerifiesPayload(t *testing.T) {
	client := fixtureClient(t)
	payload := []byte{0, 1, 2, 255}
	client.run = func(_ context.Context, name string, args []string, input io.Reader) ([]byte, []byte, error) {
		if name != "/usr/bin/ssh" {
			t.Fatalf("executable = %s", name)
		}
		got, err := io.ReadAll(input)
		if err != nil || !slices.Equal(got, payload) {
			t.Fatalf("payload = %v, %v", got, err)
		}
		command := args[len(args)-1]
		for _, expected := range []string{"sha256sum -c", "chmod 755", "'/usr/local/bin/mach-agent'", ".mach-new-fixture-123"} {
			if !strings.Contains(command, expected) {
				t.Errorf("missing %q in %s", expected, command)
			}
		}
		return nil, nil, nil
	}
	if err := client.WriteFile(t.Context(), TrustNew, "/usr/local/bin/mach-agent", payload, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := client.WriteFile(t.Context(), TrustNew, "relative", payload, 0o755); err == nil {
		t.Fatal("accepted relative upload path")
	}
}
