package control

import (
	"errors"
	"os"
	"os/exec"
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
	if err := recoverEphemeralScratch(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(run, "ephemeral-empty")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty scratch remains: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(kept, "disk.raw")); err != nil || string(data) != "owned" {
		t.Fatalf("nonempty scratch changed: %q, %v", data, err)
	}
}

func TestRecoverEphemeralScratchWaitsForInheritedLease(t *testing.T) {
	root := t.TempDir()
	scratch := filepath.Join(root, "run", "ephemeral-owned")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	lease, err := openEphemeralLease(scratch, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	disk := filepath.Join(scratch, "disk.raw")
	if err := os.WriteFile(disk, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	worker := exec.Command("sleep", "60")
	worker.ExtraFiles = []*os.File{lease}
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = worker.Process.Kill()
		_ = worker.Wait()
	})
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if err := recoverEphemeralScratch(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(disk); err != nil {
		t.Fatalf("removed a disk still leased by a worker: %v", err)
	}
	if err := worker.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = worker.Wait()
	if err := recoverEphemeralScratch(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scratch); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned scratch remains: %v", err)
	}
}
