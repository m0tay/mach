package control

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	qcow2reader "github.com/lima-vm/go-qcow2reader"
	"github.com/lima-vm/go-qcow2reader/convert"
	"github.com/lima-vm/go-qcow2reader/image/qcow2"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/logx"
)

type cloudImage struct {
	URL         string
	ChecksumURL string
	Checksum    string
	// SHA256 pins the downloaded file itself, for images Mach publishes.
	SHA256   string
	Member   string
	Filename string
	Archive  string
}

var downloadImageBytes = func(ctx context.Context, url string, destination io.Writer, maxSize int64) error {
	var curlError strings.Builder
	args := []string{"--disable", "--fail", "--silent", "--show-error", "--location"}
	if maxSize > 0 {
		args = append(args, "--max-filesize", fmt.Sprint(maxSize))
	}
	args = append(args, url)
	curl := exec.CommandContext(ctx, "/usr/bin/curl", args...)
	curl.Stdout, curl.Stderr = destination, &curlError
	if err := curl.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(curlError.String()))
	}
	return nil
}

var imageDownloader = downloadImageBytes

var cloudImages = map[string]cloudImage{
	"debian": {
		URL:         "https://cloud.debian.org/images/cloud/bookworm/latest/debian-12-genericcloud-arm64.tar.xz",
		ChecksumURL: "https://cloud.debian.org/images/cloud/bookworm/latest/SHA512SUMS",
		Checksum:    "sha512",
		Member:      "disk.raw",
		Filename:    "debian-12-genericcloud-arm64.raw",
		Archive:     "xz",
	},
	"ubuntu": {
		URL:         "https://cloud-images.ubuntu.com/releases/noble/release/ubuntu-24.04-server-cloudimg-arm64.img",
		ChecksumURL: "https://cloud-images.ubuntu.com/releases/noble/release/SHA256SUMS",
		Checksum:    "sha256",
		Filename:    "ubuntu-24.04-server-cloudimg-arm64.raw",
		Archive:     "qcow2",
	},
	// Fedora's release tree is immutable once published, so the pinned
	// release URL stays valid; its CHECKSUM file is GPG-clearsigned BSD-style
	// SHA256 lines.
	"fedora": {
		URL:         "https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/aarch64/images/Fedora-Cloud-Base-Generic-45-1.4.aarch64.qcow2",
		ChecksumURL: "https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/aarch64/images/Fedora-Cloud-45-1.4-aarch64-CHECKSUM",
		Checksum:    "sha256",
		Filename:    "Fedora-Cloud-Base-Generic-45-1.4.aarch64.raw",
		Archive:     "qcow2",
	},
	"nixos": nixosCloudImage(),
	"arch":  archCloudImage(),
}

func ensurePreparedImage(ctx context.Context, root, distro string) (string, error) {
	image, ok := cloudImages[strings.ToLower(distro)]
	if !ok {
		return "", fmt.Errorf("unsupported distribution %q; supported: debian, ubuntu, fedora, nixos, arch", distro)
	}
	cache := filepath.Join(root, "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(cache, image.Filename)
	if err := validateRawImage(target); err == nil {
		logx.From(ctx).Info("image resolve", "file", target, "cache", "hit")
		return target, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("cached image is invalid: %w", err)
	}
	if err := downloadCloudImage(ctx, target, image); err != nil {
		return "", err
	}
	logx.From(ctx).Info("image resolve", "file", target, "cache", "miss")
	return target, nil
}

func downloadRawImage(ctx context.Context, root, url, checksum string) (string, error) {
	if len(checksum) != sha256.Size*2 || checksum != strings.ToLower(checksum) {
		return "", errors.New("--image-sha256 must be 64 lowercase hexadecimal characters")
	}
	if _, err := hex.DecodeString(checksum); err != nil {
		return "", errors.New("--image-sha256 must be 64 lowercase hexadecimal characters")
	}
	cache := filepath.Join(root, "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(cache, "image-"+checksum+".raw")
	if _, err := os.Stat(target); err == nil {
		reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING)
	}
	if err := rawImageChecksum(target, checksum); err == nil {
		return target, nil
	}
	temporary, err := os.CreateTemp(cache, ".image-*.raw")
	if err != nil {
		return "", err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING)
	download := createDownloadWriter(ctx, temporary)
	if err := imageDownloader(ctx, url, download, 0); err != nil {
		temporary.Close()
		return "", fmt.Errorf("download image: %w", err)
	}
	finishCreateDownload(download)
	if err := errors.Join(temporary.Sync(), temporary.Close()); err != nil {
		return "", err
	}
	reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING)
	if err := rawImageChecksum(temporaryPath, checksum); err != nil {
		return "", err
	}
	if err := validateRawImage(temporaryPath); err != nil {
		return "", fmt.Errorf("downloaded image is invalid: %w", err)
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		return "", err
	}
	return target, nil
}

func rawImageChecksum(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return err
	}
	if actual := hex.EncodeToString(digest.Sum(nil)); actual != expected {
		return fmt.Errorf("image checksum mismatch: got %s, want %s", actual, expected)
	}
	return nil
}

func downloadCloudImage(ctx context.Context, target string, image cloudImage) (resultErr error) {
	started := time.Now()
	defer func() {
		logx.From(ctx).Info("download", "url", image.URL, "bytes", fileSize(target), "duration_ms", logx.Ms(time.Since(started)), "checksum", resultErr == nil)
	}()
	temporary, err := os.CreateTemp(filepath.Dir(target), ".image-*.raw")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	defer temporary.Close()
	source, err := downloadImageSource(ctx, target, image)
	if err != nil {
		return err
	}
	defer os.Remove(source.Name())
	defer source.Close()
	if image.Archive == "qcow2" {
		reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_CONVERTING)
		return convertQCOW2Image(target, source, temporary, temporaryPath)
	}
	reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_EXTRACTING)
	flag := "-xJOf"
	if image.Archive == "gz" {
		flag = "-xzOf"
	}
	var tarError strings.Builder
	tar := exec.CommandContext(ctx, "/usr/bin/tar", flag, source.Name(), image.Member)
	tar.Stdout, tar.Stderr = temporary, &tarError
	if err := tar.Run(); err != nil {
		return fmt.Errorf("extract cloud image: %w: %s", err, strings.TrimSpace(tarError.String()))
	}
	if err := errors.Join(temporary.Sync(), temporary.Close()); err != nil {
		return err
	}
	if err := validateRawImage(temporaryPath); err != nil {
		return fmt.Errorf("downloaded image is invalid: %w", err)
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		return err
	}
	return nil
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func downloadImageSource(ctx context.Context, target string, image cloudImage) (*os.File, error) {
	source, err := os.CreateTemp(filepath.Dir(target), ".image-*.download")
	if err != nil {
		return nil, err
	}
	reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING)
	download := createDownloadWriter(ctx, source)
	if err := downloadImageBytes(ctx, image.URL, download, 0); err != nil {
		source.Close()
		os.Remove(source.Name())
		return nil, fmt.Errorf("download cloud image: %w", err)
	}
	finishCreateDownload(download)
	if image.ChecksumURL != "" || image.SHA256 != "" {
		reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING)
	}
	if image.ChecksumURL != "" {
		if err := verifyImageChecksum(ctx, source, image); err != nil {
			source.Close()
			os.Remove(source.Name())
			return nil, err
		}
	}
	if image.SHA256 != "" {
		if err := rawImageChecksum(source.Name(), image.SHA256); err != nil {
			source.Close()
			os.Remove(source.Name())
			return nil, err
		}
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		source.Close()
		os.Remove(source.Name())
		return nil, err
	}
	return source, nil
}

func verifyImageChecksum(ctx context.Context, source *os.File, image cloudImage) error {
	var manifest bytes.Buffer
	if err := downloadImageBytes(ctx, image.ChecksumURL, &manifest, 1048576); err != nil {
		return fmt.Errorf("download cloud image checksums: %w", err)
	}
	digest, size, err := checksumHash(image.Checksum)
	if err != nil {
		return err
	}
	expected, err := checksumForFile(manifest.Bytes(), filepath.Base(image.URL), size)
	if err != nil {
		return err
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.Copy(digest, source); err != nil {
		return err
	}
	actual := hex.EncodeToString(digest.Sum(nil))
	if actual != expected {
		return fmt.Errorf("cloud image checksum mismatch: got %s, want %s", actual, expected)
	}
	return nil
}

func checksumHash(algorithm string) (hash.Hash, int, error) {
	switch algorithm {
	case "sha256":
		return sha256.New(), sha256.Size, nil
	case "sha512":
		return sha512.New(), sha512.Size, nil
	default:
		return nil, 0, fmt.Errorf("unsupported cloud image checksum algorithm %q", algorithm)
	}
}

func checksumForFile(manifest []byte, filename string, size int) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(manifest))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		// BSD style, as in Fedora's CHECKSUM: "SHA256 (file) = hex".
		if len(fields) == 4 && fields[2] == "=" && strings.HasPrefix(fields[1], "(") && strings.HasSuffix(fields[1], ")") {
			fields = []string{fields[3], strings.TrimSuffix(strings.TrimPrefix(fields[1], "("), ")")}
		}
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == filename {
			checksum := strings.ToLower(fields[0])
			decoded, err := hex.DecodeString(checksum)
			if err != nil || len(decoded) != size {
				return "", fmt.Errorf("invalid checksum for %s", filename)
			}
			return checksum, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("checksum for %s not found", filename)
}

func convertQCOW2Image(target string, source, temporary *os.File, temporaryPath string) error {
	input, err := qcow2reader.OpenWithType(source, qcow2.Type)
	if err != nil {
		return fmt.Errorf("open downloaded QCOW2 image: %w", err)
	}
	defer input.Close()
	if input.Size() <= 0 || input.Size()%512 != 0 {
		return errors.New("QCOW2 virtual disk must be nonempty and 512-byte aligned")
	}
	if err := temporary.Truncate(input.Size()); err != nil {
		return err
	}
	if err := convert.Convert(temporary, input, convert.Options{}); err != nil {
		return fmt.Errorf("convert downloaded QCOW2 image: %w", err)
	}
	if err := errors.Join(temporary.Sync(), temporary.Close()); err != nil {
		return err
	}
	if err := validateRawImage(temporaryPath); err != nil {
		return fmt.Errorf("converted image is invalid: %w", err)
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		return err
	}
	return nil
}

func validateRawImage(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size()%512 != 0 {
		return errors.New("raw image must be a nonempty 512-byte-aligned regular file")
	}
	image, err := os.Open(path)
	if err != nil {
		return err
	}
	defer image.Close()
	var magic [4]byte
	if _, err := io.ReadFull(image, magic[:]); err != nil {
		return err
	}
	if magic == [4]byte{'Q', 'F', 'I', 0xfb} {
		return errors.New("QCOW2 image must be converted to raw")
	}
	if _, err := image.Seek(1080, io.SeekStart); err == nil {
		var extMagic [2]byte
		if _, err := io.ReadFull(image, extMagic[:]); err == nil && extMagic == [2]byte{0x53, 0xef} {
			return errors.New("bare ext filesystem is not an EFI-bootable whole-disk image")
		}
	}
	return nil
}
