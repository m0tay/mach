// Package applecontainer integrates the signed Apple container runtime.
package applecontainer

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed dependency.json
var dependencyJSON []byte

type dependency struct {
	PackageURL        string `json:"package_url"`
	PackageBytes      int64  `json:"package_bytes"`
	SHA256            string `json:"sha256"`
	InstallerIdentity string `json:"installer_identity"`
	MinimumVersion    string `json:"minimum_version"`
}

var ErrUnavailable = errors.New("Apple container requires Apple Silicon macOS")

var installerRunner = func(ctx context.Context, in io.Reader, out, stderr io.Writer, target string) error {
	refuseHostInTest("installer")
	installer := exec.CommandContext(ctx, "/usr/bin/sudo", "/usr/sbin/installer", "-pkg", target, "-target", "/")
	installer.Stdin, installer.Stdout, installer.Stderr = in, out, stderr
	return installer.Run()
}

var installerCommandRunner = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, name, args...)
	command.Env = append(os.Environ(), "LC_ALL=C")
	return command.CombinedOutput()
}

// Setup verifies the locked package before launching the interactive installer.
func Setup(ctx context.Context, source string, verifyOnly bool, in io.Reader, out, stderr io.Writer) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return ErrUnavailable
	}
	pinned, err := readDependency()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "mach-container-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	target := filepath.Join(dir, "container-installer.pkg")
	if err := stagePackage(ctx, pinned, source, target); err != nil {
		return err
	}
	if err := verifySignature(ctx, target, pinned.InstallerIdentity); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Verified Apple container %s installer.\n", pinned.MinimumVersion); err != nil {
		return err
	}
	if verifyOnly {
		return nil
	}
	return installerRunner(ctx, in, out, stderr, target)
}

func readDependency() (dependency, error) {
	var pinned dependency
	if err := json.Unmarshal(dependencyJSON, &pinned); err != nil {
		return dependency{}, fmt.Errorf("read Apple container lock: %w", err)
	}
	return pinned, nil
}

func stagePackage(ctx context.Context, pinned dependency, source, target string) error {
	var input io.ReadCloser
	if source != "" {
		file, err := os.Open(source)
		if err != nil {
			return err
		}
		input = file
	} else {
		client := http.Client{Timeout: 5 * time.Minute}
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 || req.URL.Scheme != "https" {
				return errors.New("refused installer download redirect")
			}
			return nil
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, pinned.PackageURL, nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err != nil {
			return fmt.Errorf("download Apple container installer: %w", err)
		}
		if response.StatusCode != http.StatusOK {
			defer response.Body.Close()
			body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
			return fmt.Errorf("download installer: %s: %s", response.Status, strings.TrimSpace(string(body)))
		}
		input = response.Body
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	writeErr := copyPackage(output, input, pinned)
	return errors.Join(writeErr, output.Close())
}

func copyPackage(out io.Writer, in io.Reader, pinned dependency) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, pinned.PackageBytes+1))
	if err != nil {
		return err
	}
	if n != pinned.PackageBytes {
		return fmt.Errorf("installer size differs from the locked package")
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), pinned.SHA256) {
		return fmt.Errorf("installer SHA256 differs from the locked package")
	}
	return nil
}

func verifySignature(ctx context.Context, target, identity string) error {
	output, err := installerCommandRunner(ctx, "/usr/sbin/pkgutil", "--check-signature", target)
	if err != nil {
		return fmt.Errorf("check Apple installer signature: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if !hasInstallerIdentity(string(output), identity) {
		return errors.New("installer signer differs from the locked identity")
	}
	if output, err := installerCommandRunner(ctx, "/usr/sbin/spctl", "--assess", "--type", "install", target); err != nil {
		return fmt.Errorf("assess Apple installer trust: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func hasInstallerIdentity(output, identity string) bool {
	for line := range strings.SplitSeq(output, "\n") {
		if strings.TrimSpace(line) == "1. "+identity {
			return true
		}
	}
	return false
}
