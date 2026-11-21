package control

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateRawImage(t *testing.T) {
	root := t.TempDir()
	valid := filepath.Join(root, "valid.raw")
	if err := os.WriteFile(valid, make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateRawImage(valid); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(root, "invalid.raw")
	if err := os.WriteFile(invalid, make([]byte, 513), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateRawImage(invalid); err == nil {
		t.Fatal("unaligned image was accepted")
	}
	if err := validateRawImage(filepath.Join(root, "missing.raw")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing image: %v", err)
	}
}

func TestCloudImageCatalog(t *testing.T) {
	for _, distro := range []string{"debian", "ubuntu"} {
		image := cloudImages[distro]
		if image.URL == "" || image.Member == "" || image.Filename == "" || image.Archive == "" {
			t.Errorf("incomplete %s catalog entry: %+v", distro, image)
		}
	}
}
