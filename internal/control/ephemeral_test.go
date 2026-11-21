package control

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestEphemeralTemplateSelection(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "templates", "alpine")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "template.json"), []byte(`{"machine_id":"fixture","cpus":2,"memory_mib":2048}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(root, "templates", "redirected")); err != nil {
		t.Fatal(err)
	}
	data, path, err := loadEphemeralTemplate(root, "alpine")
	if err != nil || data.MachineID != "fixture" || data.CPUs != 2 || data.MemoryMiB != 2048 || path != filepath.Join(dir, "disk.raw") {
		t.Fatalf("resolve alpine template: %+v, %q, %v", data, path, err)
	}
	for distro, code := range map[string]codes.Code{
		"../alpine": codes.InvalidArgument, "missing": codes.NotFound, "redirected": codes.FailedPrecondition,
	} {
		if _, _, err := loadEphemeralTemplate(root, distro); status.Code(err) != code {
			t.Errorf("template %q: %v", distro, err)
		}
	}
}

func TestRemoveEmptyEphemeralScratch(t *testing.T) {
	root := t.TempDir()
	run := filepath.Join(root, "run")
	if err := os.MkdirAll(filepath.Join(run, "ephemeral-empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(run, "ephemeral-active")
	if err := os.MkdirAll(kept, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kept, "disk.raw"), []byte("owned"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeEmptyEphemeralScratch(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(run, "ephemeral-empty")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty scratch remains: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(kept, "disk.raw")); err != nil || string(data) != "owned" {
		t.Fatalf("nonempty scratch changed: %q, %v", data, err)
	}
}
