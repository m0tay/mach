package control

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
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
		"exec " + linuxBuilderNixBin + "/nix-daemon --stdio",
		"ExecStart=" + linuxBuilderNixBin + "/nix-daemon",
		"| sha256sum --check",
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
	for _, tc := range []struct{ cpus, jobs uint32 }{{0, 1}, {1, 1}, {4, 4}, {64, 32}} {
		record, err := linuxBuilderRecord(dir, 23456, hostKey, tc.cpus)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("ssh-ng://mach-nix@127.0.0.1:23456 aarch64-linux %s %d 1 big-parallel - %s\n", filepath.Join(dir, "client"), tc.jobs, base64.StdEncoding.EncodeToString(hostKey))
		if record != want {
			t.Errorf("record with %d CPUs = %q, want %q", tc.cpus, record, want)
		}
	}
	if _, err := linuxBuilderRecord(filepath.Join(t.TempDir(), "unsafe dir"), 23456, hostKey, 1); err == nil {
		t.Fatal("builder machines record accepted a key path with whitespace")
	}
}

func TestLinuxBuilderScriptsAreValidShell(t *testing.T) {
	for name, script := range map[string]string{
		"setup":   linuxBuilderSetupScript,
		"gc":      linuxBuilderGCScript,
		"disable": linuxBuilderDisableScript,
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("/bin/sh", "-n")
			cmd.Stdin = strings.NewReader(script)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("invalid shell script: %v\n%s", err, output)
			}
		})
	}
}
