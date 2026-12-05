package applecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"
)

// Runner runs argv with stdin. The CLI supplies one that execs /usr/bin/sudo.
type Runner func(ctx context.Context, argv []string, stdin []byte) error

// ErrPrinted means the command was recorded for the user instead of run.
var ErrPrinted = errors.New("command printed instead of run")

// ConfigPath is Apple container's per-user configuration file.
func ConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "container", "config.toml"), nil
}

// ConfigureDNS makes Mach's container domain resolve on the host (enable) or
// removes that setup (disable). It edits only the [dns] domain key in
// configPath, creates or deletes the Apple DNS domain through sudo, and
// restarts the Apple service only if it was running and the domain command ran.
func ConfigureDNS(ctx context.Context, enable, force bool, configPath string, sudo Runner, out io.Writer) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return ErrUnavailable
	}
	executable, err := findExecutable(os.Getenv, os.Stat, exec.LookPath)
	if err != nil {
		return fmt.Errorf("Apple container is not installed (run machctl container setup): %w", err)
	}
	run := executableRunner(executable)
	inspect := func(ctx context.Context) (Snapshot, error) { return inspectEngine(ctx, run, false) }
	return configureDNS(ctx, enable, force, configPath, executable, inspect, run, sudo, waitContext, out)
}

func configureDNS(ctx context.Context, enable, force bool, configPath, executable string, inspect func(context.Context) (Snapshot, error), run func(context.Context, ...string) ([]byte, error), sudo Runner, wait func(context.Context, time.Duration) error, out io.Writer) error {
	before, err := inspect(ctx)
	if err != nil {
		return err
	}
	if !before.Compatible {
		return errors.New(before.Diagnostic)
	}
	wasRunning := before.State == "running"

	original, err := os.ReadFile(configPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	edit := ClearDefaultDomain
	if enable {
		edit = SetDefaultDomain
	}
	updated, changed, err := edit(original, dnsDomain, force)
	if err != nil {
		return fmt.Errorf("%s: %w", configPath, err)
	}
	if changed {
		if err := writeConfig(configPath, updated); err != nil {
			return err
		}
	}

	// The domain list is readable only while the service runs; when stopped
	// the sudo step is attempted regardless.
	listed := false
	if wasRunning {
		output, err := run(ctx, "system", "dns", "list", "--format", "json")
		if err != nil {
			return err
		}
		var domains []string
		if err := json.Unmarshal(output, &domains); err != nil {
			return fmt.Errorf("decode Apple container DNS domains: %w", err)
		}
		listed = slices.Contains(domains, dnsDomain)
	}
	verb := "delete"
	if enable {
		verb = "create"
	}
	pending := false
	if (enable && !listed) || (!enable && (listed || !wasRunning)) {
		if err := sudo(ctx, []string{"/usr/bin/sudo", executable, "system", "dns", verb, dnsDomain}, nil); err != nil && !errors.Is(err, ErrPrinted) {
			return fmt.Errorf("container system dns %s %s: %w", verb, dnsDomain, err)
		} else if err != nil {
			pending = true
		}
	}
	if changed && wasRunning && !pending {
		if _, err := setRunning(ctx, false, inspect, run, wait); err != nil {
			return err
		}
		if _, err := setRunning(ctx, true, inspect, run, wait); err != nil {
			return err
		}
	}
	state := "disabled"
	if enable {
		state = "enabled"
	}
	if pending {
		if changed && wasRunning {
			_, err = fmt.Fprintf(out, "Apple container DNS configuration updated for %s; run the printed command, then restart the service (%s system stop && %s system start)\n", dnsDomain, executable, executable)
		} else if changed {
			_, err = fmt.Fprintf(out, "Apple container DNS configuration updated for %s; run the printed command to finish\n", dnsDomain)
		} else {
			_, err = fmt.Fprintf(out, "Apple container DNS domain operation pending for %s; run the printed command to finish\n", dnsDomain)
		}
		return err
	}
	_, err = fmt.Fprintf(out, "Apple container DNS %s for %s\n", state, dnsDomain)
	return err
}

// writeConfig atomically replaces path, creating its directory when needed and
// keeping an existing file's mode.
func writeConfig(path string, data []byte) error {
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".config.toml-")
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	chmodErr := file.Chmod(mode)
	closeErr := file.Close()
	if err := errors.Join(writeErr, chmodErr, closeErr); err != nil {
		os.Remove(file.Name())
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		os.Remove(file.Name())
		return err
	}
	return nil
}
