package control

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDockerPolicyRoundTripAndPermissions(t *testing.T) {
	root := t.TempDir()
	want := dockerPolicy{Enabled: true, MachineID: "fixture-id", Name: "mach-system"}
	if err := writeDockerPolicy(root, want); err != nil {
		t.Fatal(err)
	}
	got, present, err := readDockerPolicy(root)
	if err != nil || !present || !got.Enabled || got.MachineID != want.MachineID || got.Name != want.Name {
		t.Fatalf("policy = %#v, %t, %v", got, present, err)
	}
	info, err := os.Stat(dockerPolicyPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("policy mode = %v", info.Mode().Perm())
	}
}

func TestDockerPolicyRefusesSymlinkDirectoryAndLooseFile(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	if err := os.Symlink(external, filepath.Join(root, "engines")); err != nil {
		t.Fatal(err)
	}
	policy := dockerPolicy{MachineID: "fixture-id", Name: "mach-system"}
	if err := writeDockerPolicy(root, policy); err == nil {
		t.Fatal("writeDockerPolicy accepted a symlinked engine directory")
	}
	if entries, err := os.ReadDir(external); err != nil || len(entries) != 0 {
		t.Fatalf("external directory changed: %v, %v", entries, err)
	}
	if err := os.Remove(filepath.Join(root, "engines")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "engines"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dockerPolicyPath(root), []byte(`{"schema":1,"enabled":true,"machine_id":"fixture-id","name":"mach-system"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readDockerPolicy(root); err == nil {
		t.Fatal("readDockerPolicy accepted a policy readable by other users")
	}
}
