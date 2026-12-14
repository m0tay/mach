package control

import (
	"github.com/m0tay/mach/internal/distro"
	"strings"
	"testing"
)

// Every catalog image is verified: by the vendor manifest or a pinned SHA256.
func TestOfficialCloudImagesHaveChecksumManifests(t *testing.T) {
	for distro, image := range cloudImages {
		if image.SHA256 != "" {
			// Mach-published images are pinned in source instead of a manifest.
			if image.ChecksumURL != "" || !strings.HasPrefix(image.URL, "https://") || len(image.SHA256) != 64 {
				t.Errorf("%s pinned image must be HTTPS with only a 64-hex SHA256: %+v", distro, image)
			}
			continue
		}
		if image.ChecksumURL == "" {
			t.Errorf("%s image has no checksum manifest", distro)
		}
		if !strings.HasPrefix(image.ChecksumURL, "https://") {
			t.Errorf("%s checksum manifest is not HTTPS: %q", distro, image.ChecksumURL)
		}
		if _, _, err := checksumHash(image.Checksum); err != nil {
			t.Errorf("%s image checksum algorithm: %v", distro, err)
		}
	}
}

func TestChecksumForFile(t *testing.T) {
	const checksum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	manifest := []byte(checksum + "  first.img\n" + strings.ToUpper(checksum) + " *wanted.img\n")

	got, err := checksumForFile(manifest, "wanted.img", 32)
	if err != nil {
		t.Fatal(err)
	}
	if got != checksum {
		t.Fatalf("checksum = %q, want %q", got, checksum)
	}
}

func TestChecksumForFileRejectsMissingAndMalformedEntries(t *testing.T) {
	if _, err := checksumForFile([]byte("not-a-checksum  wanted.img\n"), "wanted.img", 32); err == nil {
		t.Fatal("malformed checksum was accepted")
	}
	if _, err := checksumForFile([]byte(strings.Repeat("0", 64)+"  other.img\n"), "wanted.img", 32); err == nil {
		t.Fatal("missing checksum was accepted")
	}
}

func TestChecksumForFileBSDStyle(t *testing.T) {
	const checksum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	manifest := []byte("-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\n# other.qcow2: 1 bytes\nSHA256 (other.qcow2) = " +
		strings.Repeat("1", 64) + "\nSHA256 (wanted.qcow2) = " + checksum + "\n")
	got, err := checksumForFile(manifest, "wanted.qcow2", 32)
	if err != nil || got != checksum {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestEveryDistroHasCloudImage(t *testing.T) {
	for _, d := range distro.All() {
		if _, ok := cloudImages[d.Name]; !ok {
			t.Errorf("distro %q has no cloudImages entry", d.Name)
		}
	}
}
