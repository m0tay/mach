package control

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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
	qcow := filepath.Join(root, "qcow.img")
	disk := make([]byte, 512)
	copy(disk, "QFI\xfb")
	if err := os.WriteFile(qcow, disk, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateRawImage(qcow); err == nil {
		t.Fatal("accepted a sector-aligned QCOW2 image as raw")
	}
	bareFilesystem := filepath.Join(root, "bare-ext4.img")
	disk = make([]byte, 2048)
	// An ext filesystem superblock begins at byte 1024; its magic is at
	// offset 56 within that superblock. This is a filesystem image, not an
	// EFI-bootable whole disk image.
	disk[1080], disk[1081] = 0x53, 0xef
	if err := os.WriteFile(bareFilesystem, disk, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateRawImage(bareFilesystem); err == nil {
		t.Fatal("accepted a bare ext filesystem as an EFI-bootable raw disk")
	}
	if err := validateRawImage(filepath.Join(root, "missing.raw")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing image: %v", err)
	}
}

func TestCloudImageCatalog(t *testing.T) {
	for _, distro := range []string{"debian", "ubuntu"} {
		image := cloudImages[distro]
		if image.URL == "" || image.Filename == "" || image.Archive == "" {
			t.Errorf("incomplete %s catalog entry: %+v", distro, image)
		}
		if image.Archive != "qcow2" && image.Member == "" {
			t.Errorf("archive catalog entry lacks member: %+v", image)
		}
	}
	if image := cloudImages["ubuntu"]; image.Archive != "qcow2" || image.Member != "" {
		t.Errorf("Ubuntu must use Canonical's bootable direct QCOW2 image: %+v", image)
	}
}

func TestDownloadPublishesOnlyCompleteImage(t *testing.T) {
	payload := bytes.Repeat([]byte{'a'}, 1024)
	var archive bytes.Buffer
	compressed := gzip.NewWriter(&archive)
	tarball := tar.NewWriter(compressed)
	if err := tarball.WriteHeader(&tar.Header{Name: "disk.raw", Mode: 0o600, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarball.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tarball.Close(), compressed.Close()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/truncated" {
			out.Header().Set("Content-Length", strconv.Itoa(archive.Len()+512))
		}
		_, _ = io.Copy(out, bytes.NewReader(archive.Bytes()))
	}))
	defer server.Close()
	root := t.TempDir()
	image := cloudImage{URL: server.URL + "/truncated", Member: "disk.raw", Archive: "gz"}
	target := filepath.Join(root, "cached.raw")
	if err := downloadCloudImage(t.Context(), target, image); err == nil {
		t.Fatal("incomplete HTTP transfer succeeded")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("failed acquisition left cached state: %v, %v", entries, err)
	}
	image.URL = server.URL + "/complete"
	if err := downloadCloudImage(t.Context(), target, image); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("cached image differs from archive member: %v", err)
	}
}
