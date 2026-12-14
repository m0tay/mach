package control

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxBuilderDoesNotOptInOrCreateState(t *testing.T) {
	t.Setenv("MACH_LINUX_BUILDER", "")
	s := &server{root: t.TempDir()}
	got := s.getLinuxBuilder()
	if got.GetEngine().GetState() != "disabled" {
		t.Fatalf("builder state = %q, want disabled", got.GetEngine().GetState())
	}
	if _, err := os.Lstat(s.builderDir()); !os.IsNotExist(err) {
		t.Fatalf("status created builder state: lstat error = %v", err)
	}
}

func TestLinuxBuilderKeysArePrivateAndScriptPinsLoopbackSSH(t *testing.T) {
	s := &server{root: t.TempDir()}
	clientPub, hostKey, hostPub, err := s.builderKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(clientPub) == 0 || len(hostKey) == 0 || len(hostPub) == 0 {
		t.Fatal("builder keys are empty")
	}
	for _, name := range []string{"client", "host"} {
		info, err := os.Stat(filepath.Join(s.builderDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s key permissions = %04o, want no group/other access", name, info.Mode().Perm())
		}
	}

	script := linuxBuilderSetupScript
	for _, required := range []string{
		"ListenAddress 127.0.0.1",
		"ForceCommand /var/lib/mach-linux-builder/serve",
		"DisableForwarding yes",
		"[ \"$SSH_ORIGINAL_COMMAND\" = 'nix-daemon --stdio' ]",
		"sandbox = true",
		"InaccessiblePaths=-/Users",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("builder script lacks security setting %q", required)
		}
	}
	if strings.Contains(script, "ListenAddress 0.0.0.0") || strings.Contains(script, "ListenAddress ::") {
		t.Fatal("builder SSH script binds a non-loopback address")
	}
}

func TestLinuxBuilderRecordPinsHostAndRejectsUnsafeKeyPath(t *testing.T) {
	hostKey := []byte("ssh-ed25519 AAAATEST builder-host")
	dir := filepath.Join(t.TempDir(), "linux-builder")
	record, err := linuxBuilderRecord(dir, 23456, hostKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		"ssh-ng://mach-nix@127.0.0.1:23456",
		"aarch64-linux",
		filepath.Join(dir, "client"),
		base64.StdEncoding.EncodeToString(hostKey),
	} {
		if !strings.Contains(record, value) {
			t.Errorf("builder machines record lacks %q", value)
		}
	}
	if _, err := linuxBuilderRecord(filepath.Join(t.TempDir(), "unsafe dir"), 23456, hostKey); err == nil {
		t.Fatal("builder machines record accepted a key path with whitespace")
	}
}
