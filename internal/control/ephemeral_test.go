package control

import (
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
