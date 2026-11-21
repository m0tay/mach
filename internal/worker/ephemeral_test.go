package worker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEphemeralDiskPreservesSourceAndCleansUp(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "base.raw")
	if err := os.WriteFile(source, []byte("base"), 0o400); err != nil {
		t.Fatal(err)
	}
	workErr := errors.New("fixture VM failed")
	err := withEphemeralDisk(source, root, func(source, target string) error {
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o400)
	}, func(target string) error {
		if err := os.WriteFile(target, []byte("changed"), 0o600); err != nil {
			t.Fatal(err)
		}
		return workErr
	})
	if !errors.Is(err, workErr) {
		t.Fatalf("ephemeral fixture: %v", err)
	}
	if err := withEphemeralDisk(source, root, os.Link, func(string) error {
		t.Fatal("hard link was passed to a writable worker")
		return nil
	}); err == nil {
		t.Fatal("hard link accepted as an independent clone")
	}
	data, err := os.ReadFile(source)
	if err != nil || string(data) != "base" {
		t.Fatalf("source changed: %q, %v", data, err)
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 1 || files[0].Name() != "base.raw" {
		t.Fatalf("ephemeral data remains: %v, %v", files, err)
	}
}
