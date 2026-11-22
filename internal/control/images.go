package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	qcow2reader "github.com/lima-vm/go-qcow2reader"
	"github.com/lima-vm/go-qcow2reader/convert"
	"github.com/lima-vm/go-qcow2reader/image/qcow2"
)

type cloudImage struct {
	URL      string
	Member   string
	Filename string
	Archive  string
}

var cloudImages = map[string]cloudImage{
	"debian": {
		URL:      "https://cloud.debian.org/images/cloud/bookworm/latest/debian-12-genericcloud-arm64.tar.xz",
		Member:   "disk.raw",
		Filename: "debian-12-genericcloud-arm64.raw",
		Archive:  "xz",
	},
	"ubuntu": {
		URL:      "https://cloud-images.ubuntu.com/releases/noble/release/ubuntu-24.04-server-cloudimg-arm64.img",
		Filename: "ubuntu-24.04-server-cloudimg-arm64.raw",
		Archive:  "qcow2",
	},
}

func ensurePreparedImage(ctx context.Context, root, distro string) (string, error) {
	image, ok := cloudImages[strings.ToLower(distro)]
	if !ok {
		return "", fmt.Errorf("unsupported distribution %q; supported: debian, ubuntu", distro)
	}
	cache := filepath.Join(root, "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(cache, image.Filename)
	if err := validateRawImage(target); err == nil {
		return target, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("cached image is invalid: %w", err)
	}
	if err := downloadCloudImage(ctx, target, image); err != nil {
		return "", err
	}
	return target, nil
}

func downloadCloudImage(ctx context.Context, target string, image cloudImage) error {
	temporary, err := os.CreateTemp(filepath.Dir(target), ".image-*.raw")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	defer temporary.Close()
	if image.Archive == "qcow2" {
		return downloadQCOW2Image(ctx, target, image.URL, temporary, temporaryPath)
	}
	flag := "-xJOf"
	if image.Archive == "gz" {
		flag = "-xzOf"
	}
	curl := exec.CommandContext(ctx, "/usr/bin/curl", "--disable", "--fail", "--silent", "--show-error", "--location", image.URL)
	tar := exec.CommandContext(ctx, "/usr/bin/tar", flag, "-", image.Member)
	pipe, err := curl.StdoutPipe()
	if err != nil {
		return err
	}
	var curlError, tarError strings.Builder
	curl.Stderr = &curlError
	tar.Stdin, tar.Stdout, tar.Stderr = pipe, temporary, &tarError
	if err := curl.Start(); err != nil {
		return err
	}
	if err := tar.Start(); err != nil {
		_ = curl.Process.Kill()
		_ = curl.Wait()
		return err
	}
	tarWait := tar.Wait()
	var drainErr error
	if tarWait == nil {
		// tar may exit after the archive end marker while curl still has
		// bytes to deliver. Drain the pipe before checking the HTTP result.
		_, drainErr = io.Copy(io.Discard, pipe)
	} else {
		_ = curl.Process.Kill()
	}
	curlWait := curl.Wait()
	if err := errors.Join(tarWait, drainErr, curlWait); err != nil {
		return fmt.Errorf("download/extract cloud image: %w: %s %s", err, strings.TrimSpace(curlError.String()), strings.TrimSpace(tarError.String()))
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

func downloadQCOW2Image(ctx context.Context, target, url string, temporary *os.File, temporaryPath string) error {
	source, err := os.CreateTemp(filepath.Dir(target), ".image-*.qcow2")
	if err != nil {
		return err
	}
	sourcePath := source.Name()
	defer os.Remove(sourcePath)
	defer source.Close()
	var curlError strings.Builder
	curl := exec.CommandContext(ctx, "/usr/bin/curl", "--disable", "--fail", "--silent", "--show-error", "--location", url)
	curl.Stdout, curl.Stderr = source, &curlError
	if err := curl.Run(); err != nil {
		return fmt.Errorf("download cloud image: %w: %s", err, strings.TrimSpace(curlError.String()))
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return err
	}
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
