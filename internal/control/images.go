package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
		URL:      "https://cloud-images.ubuntu.com/releases/noble/release/ubuntu-24.04-server-cloudimg-arm64.tar.gz",
		Member:   "noble-server-cloudimg-arm64.img",
		Filename: "ubuntu-24.04-server-cloudimg-arm64.raw",
		Archive:  "gz",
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
	temporary, err := os.CreateTemp(cache, ".image-*.raw")
	if err != nil {
		return "", err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return "", err
	}
	flag := "-xJOf"
	if image.Archive == "gz" {
		flag = "-xzOf"
	}
	curl := exec.CommandContext(ctx, "/usr/bin/curl", "--fail", "--silent", "--show-error", "--location", image.URL)
	tar := exec.CommandContext(ctx, "/usr/bin/tar", flag, "-", image.Member)
	pipe, err := curl.StdoutPipe()
	if err != nil {
		temporary.Close()
		return "", err
	}
	var curlError, tarError strings.Builder
	curl.Stderr = &curlError
	tar.Stdin, tar.Stdout, tar.Stderr = pipe, temporary, &tarError
	if err := curl.Start(); err != nil {
		temporary.Close()
		return "", err
	}
	if err := tar.Start(); err != nil {
		_ = curl.Process.Kill()
		_ = curl.Wait()
		temporary.Close()
		return "", err
	}
	tarWait := tar.Wait()
	curlWait := curl.Wait()
	if err := errors.Join(tarWait, curlWait); err != nil {
		temporary.Close()
		return "", fmt.Errorf("download/extract cloud image: %w: %s %s", err, strings.TrimSpace(curlError.String()), strings.TrimSpace(tarError.String()))
	}
	if err := errors.Join(temporary.Sync(), temporary.Close()); err != nil {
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

func validateRawImage(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size()%512 != 0 {
		return errors.New("raw image must be a nonempty 512-byte-aligned regular file")
	}
	return nil
}
