package control

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestNixOSCreateImageRules(t *testing.T) {
	root := t.TempDir()
	s := &server{root: root, nativeWorkers: true}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Distro: "nixos", Image: "/tmp/image.raw", Network: "lan"}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "named networks are not supported") {
		t.Fatalf("named network error = %v", err)
	}

	image := filepath.Join(root, "nixos.raw")
	if err := os.WriteFile(image, bytes.Repeat([]byte("x"), 512), 0o600); err != nil {
		t.Fatal(err)
	}
	oldAgent, oldSeed := machineBundledGuestAgent, seedImageBuilder
	machineBundledGuestAgent = func() ([]byte, error) { return []byte("agent"), nil }
	seedImageBuilder = func(_ context.Context, seed, _ string) error { return os.WriteFile(seed, make([]byte, 512), 0o600) }
	t.Cleanup(func() { machineBundledGuestAgent, seedImageBuilder = oldAgent, oldSeed })
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "nixos", Distro: "nixos", Image: image, Isolated: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "machines", "nixos", "cidata.iso")); err != nil {
		t.Fatalf("managed seed missing: %v", err)
	}
}

func TestDownloadRawImage(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 512)
	sum := sha256.Sum256(data)
	checksum := hex.EncodeToString(sum[:])
	old := imageDownloader
	calls := 0
	imageDownloader = func(_ context.Context, _ string, out io.Writer, _ int64) error {
		calls++
		_, err := out.Write(data)
		return err
	}
	t.Cleanup(func() { imageDownloader = old })
	root := t.TempDir()
	if _, err := downloadRawImage(t.Context(), root, "https://example.test/image.raw", checksum); err != nil {
		t.Fatal(err)
	}
	if _, err := downloadRawImage(t.Context(), root, "https://example.test/image.raw", checksum); err != nil || calls != 1 {
		t.Fatalf("cache reuse calls=%d err=%v", calls, err)
	}
	if _, err := downloadRawImage(t.Context(), root, "https://example.test/image.raw", strings.Repeat("0", 64)); err == nil {
		t.Fatal("checksum mismatch accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "cache", "image-"+strings.Repeat("0", 64)+".raw")); !os.IsNotExist(err) {
		t.Fatalf("bad cache file exists: %v", err)
	}
}

func TestCloneOrCopyMakesReadOnlyImageWritable(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "image.raw")
	if err := os.WriteFile(source, make([]byte, 4096), 0o444); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(directory, "disk.raw")
	if err := cloneOrCopy(source, target); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("disk mode = %v, want 0600", info.Mode().Perm())
	}
	if err := os.Truncate(target, 1<<20); err != nil {
		t.Fatalf("disk is not writable: %v", err)
	}
}

func TestNixOSPinnedImageCatalog(t *testing.T) {
	image := cloudImages["nixos"]
	if !strings.HasPrefix(image.URL, "https://github.com/m0tay/mach/releases/download/nixos-image-") || !strings.HasSuffix(image.URL, "/nixos-guest-aarch64.tar.xz") {
		t.Fatalf("unexpected NixOS image URL %q", image.URL)
	}
	if decoded, err := hex.DecodeString(image.SHA256); err != nil || len(decoded) != sha256.Size || image.SHA256 != strings.ToLower(image.SHA256) {
		t.Fatalf("NixOS image SHA256 is not a lowercase sha256: %q", image.SHA256)
	}
	if image.Member != "disk.raw" || image.Archive != "xz" || !strings.Contains(image.Filename, image.SHA256[:16]) {
		t.Fatalf("incomplete NixOS catalog entry: %+v", image)
	}
}

// A pinned image is verified before extraction; a mismatch caches nothing.
func TestPinnedImageChecksum(t *testing.T) {
	payload := bytes.Repeat([]byte{'n'}, 1024)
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
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) {
		_, _ = io.Copy(out, bytes.NewReader(archive.Bytes()))
	}))
	defer server.Close()
	sum := sha256.Sum256(archive.Bytes())
	root := t.TempDir()
	target := filepath.Join(root, "nixos.raw")
	image := cloudImage{URL: server.URL, SHA256: strings.Repeat("0", 64), Member: "disk.raw", Archive: "gz"}
	if err := downloadCloudImage(t.Context(), target, image); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("mismatched pin error = %v", err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("mismatched pin left files: %v", entries)
	}
	image.SHA256 = hex.EncodeToString(sum[:])
	progress := &createProgress{updates: make(chan *api.CreateMachineProgress, 16)}
	ctx := context.WithValue(t.Context(), createProgressKey{}, progress)
	if err := downloadCloudImage(ctx, target, image); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("pinned image differs: %v", err)
	}
	close(progress.updates)
	var phases []api.CreateMachinePhase
	var downloaded uint64
	for update := range progress.updates {
		if len(phases) == 0 || phases[len(phases)-1] != update.GetPhase() {
			phases = append(phases, update.GetPhase())
		}
		downloaded = max(downloaded, update.GetBytesDownloaded())
	}
	want := []api.CreateMachinePhase{
		api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING,
		api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING,
		api.CreateMachinePhase_CREATE_MACHINE_PHASE_EXTRACTING,
	}
	if !slices.Equal(phases, want) || downloaded != uint64(archive.Len()) {
		t.Fatalf("archive progress = %v, %d bytes; want %v, %d bytes", phases, downloaded, want, archive.Len())
	}
}

// Without --image, vm create nixos resolves the pinned release image.
func TestNixOSCreateWithoutImageUsesPinnedImage(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, cloudImages["nixos"].Filename), make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	oldAgent, oldSeed := machineBundledGuestAgent, seedImageBuilder
	machineBundledGuestAgent = func() ([]byte, error) { return []byte("agent"), nil }
	seedImageBuilder = func(_ context.Context, seed, _ string) error { return os.WriteFile(seed, make([]byte, 512), 0o600) }
	t.Cleanup(func() { machineBundledGuestAgent, seedImageBuilder = oldAgent, oldSeed })
	s := &server{root: root, nativeWorkers: true}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "nix", Distro: "nixos", Isolated: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "machines", "nix", "cidata.iso")); err != nil {
		t.Fatalf("seed missing: %v", err)
	}
}
