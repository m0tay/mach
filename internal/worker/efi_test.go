package worker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManagedEFIStoreAndDisposableCopy(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "disk.raw")
	store, exists, cleanup, err := prepareEFIVariables(disk, true)
	if err != nil || exists || store != filepath.Join(filepath.Dir(disk), "efi_vars.bin") {
		t.Fatalf("prepare new EFI store: %q, %v, %v", store, exists, err)
	}
	if err := os.WriteFile(store, []byte("EFI payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanup()
	persisted, exists, cleanup, err := prepareEFIVariables(disk, true)
	if err != nil || !exists || persisted != store {
		t.Fatalf("prepare managed EFI again: %q, %v, %v", persisted, exists, err)
	}
	defer cleanup()
	disposable, exists, discard, err := prepareEFIVariables(disk, false)
	if err != nil || !exists || disposable == store {
		t.Fatalf("prepare disposable EFI: %q, %v, %v", disposable, exists, err)
	}
	defer discard()
	data, err := os.ReadFile(disposable)
	if err != nil || string(data) != "EFI payload" {
		t.Fatalf("disposable EFI content: %q, %v", data, err)
	}
	if err := os.WriteFile(disposable, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(store)
	if err != nil || string(data) != "EFI payload" {
		t.Fatalf("disposable worker modified source EFI: %q, %v", data, err)
	}
}

func TestManagedEFIRejectsSymlink(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.Symlink("/somewhere/else", filepath.Join(filepath.Dir(disk), "efi_vars.bin")); err != nil {
		t.Fatal(err)
	}
	if _, _, cleanup, err := prepareEFIVariables(disk, true); err == nil {
		cleanup()
		t.Fatal("accepted symbolic link as a managed EFI store")
	}
}
