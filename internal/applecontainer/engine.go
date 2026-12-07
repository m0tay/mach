package applecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	transitionTimeout = 60 * time.Second
	pollInterval      = 500 * time.Millisecond
	dnsDomain         = "container.mach.local"
)

var commonExecutablePaths = []string{
	"/usr/local/bin/container",
	"/opt/homebrew/bin/container",
}

var executableFinder = func() (string, error) { return findExecutable(os.Getenv, os.Stat, exec.LookPath) }
var containerRunner = func(executable string) func(context.Context, ...string) ([]byte, error) {
	refuseHostInTest("container " + executable)
	return executableRunner(executable)
}

// refuseHostInTest stops any test binary, in any package, from driving the
// user's real Apple container install. Fakes under os.TempDir() are allowed.
func refuseHostInTest(what string) {
	if !testing.Testing() {
		return
	}
	fields := strings.Fields(what)
	if len(fields) > 1 && filepath.IsAbs(fields[1]) && strings.HasPrefix(filepath.Clean(fields[1]), filepath.Clean(os.TempDir())+string(filepath.Separator)) {
		return
	}
	panic("host side effect in test: " + what)
}

type Snapshot struct {
	Version    string
	State      string
	Compatible bool
	Diagnostic string
	Clusters   []Cluster
	DNSDomains []string
	// DefaultDNSDomain is the [dns] domain from `system property list`.
	DefaultDNSDomain string
}

type Cluster struct {
	ID     string `json:"id"`
	Status struct {
		State string `json:"state"`
	} `json:"status"`
}

func Inspect(ctx context.Context, includeClusters bool) (Snapshot, error) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return Snapshot{}, ErrUnavailable
	}
	executable, err := executableFinder()
	if errors.Is(err, os.ErrNotExist) {
		return Snapshot{State: "not installed"}, nil
	} else if err != nil {
		return Snapshot{}, err
	}
	return inspectEngine(ctx, containerRunner(executable), includeClusters)
}

func findExecutable(getenv func(string) string, stat func(string) (os.FileInfo, error), lookPath func(string) (string, error)) (string, error) {
	for _, candidate := range commonExecutablePaths {
		info, err := stat(candidate)
		if err == nil {
			if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
				return "", fmt.Errorf("Apple container executable %s is not an executable regular file", candidate)
			}
			return candidate, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspect Apple container executable %s: %w", candidate, err)
		}
	}
	if strings.TrimSpace(getenv("PATH")) == "" {
		return "", os.ErrNotExist
	}
	candidate, err := lookPath("container")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", os.ErrNotExist
		}
		return "", fmt.Errorf("locate Apple container executable on PATH: %w", err)
	}
	if !filepath.IsAbs(candidate) {
		return "", errors.New("Apple container executable resolved to a non-absolute path")
	}
	info, err := stat(candidate)
	if err != nil {
		return "", fmt.Errorf("inspect Apple container executable on PATH: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return "", errors.New("Apple container executable on PATH is not an executable regular file")
	}
	return candidate, nil
}

func inspectEngine(ctx context.Context, run func(context.Context, ...string) ([]byte, error), includeClusters bool) (Snapshot, error) {
	pinned, err := readDependency()
	if err != nil {
		return Snapshot{}, err
	}
	versionOutput, err := run(ctx, "system", "version", "--format", "json")
	if err != nil {
		return Snapshot{}, err
	}
	var versions []struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(versionOutput, &versions); err != nil {
		return Snapshot{}, fmt.Errorf("decode Apple container version: %w", err)
	}
	var snapshot Snapshot
	for _, value := range versions {
		if value.AppName == "container" && value.Version != "" {
			snapshot.Version = strings.TrimPrefix(value.Version, "v")
			break
		}
	}
	if snapshot.Version == "" {
		return Snapshot{}, errors.New("Apple container version response has no CLI version")
	}
	compatible, err := compatibleVersion(snapshot.Version, pinned.MinimumVersion)
	if err != nil {
		return Snapshot{}, err
	}
	if !compatible {
		snapshot.State = "unverified version"
		snapshot.Diagnostic = fmt.Sprintf("Mach requires Apple container %s or newer within major version 1", pinned.MinimumVersion)
		return snapshot, nil
	}
	snapshot.Compatible = true
	statusOutput, statusErr := run(ctx, "system", "status", "--format", "json")
	var state struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(statusOutput, &state); err != nil {
		if statusErr != nil {
			return Snapshot{}, statusErr
		}
		return Snapshot{}, fmt.Errorf("decode Apple container status: %w", err)
	}
	switch state.Status {
	case "running":
		if statusErr != nil {
			return Snapshot{}, statusErr
		}
		snapshot.State = "running"
	case "unregistered", "not running":
		snapshot.State = "stopped"
		snapshot.Diagnostic = state.Status
	default:
		return Snapshot{}, fmt.Errorf("unknown Apple container status %q", state.Status)
	}
	if includeClusters && snapshot.State == "running" {
		output, err := run(ctx, "cluster", "list", "--format", "json")
		if err != nil {
			return Snapshot{}, err
		}
		if err := json.Unmarshal(output, &snapshot.Clusters); err != nil {
			return Snapshot{}, fmt.Errorf("decode Apple container clusters: %w", err)
		}
		slices.SortFunc(snapshot.Clusters, func(a, b Cluster) int { return strings.Compare(a.ID, b.ID) })
		output, err = run(ctx, "system", "dns", "list", "--format", "json")
		if err != nil {
			return Snapshot{}, err
		}
		if err := json.Unmarshal(output, &snapshot.DNSDomains); err != nil {
			return Snapshot{}, fmt.Errorf("decode Apple container DNS domains: %w", err)
		}
		slices.Sort(snapshot.DNSDomains)
		if !slices.Contains(snapshot.DNSDomains, dnsDomain) {
			snapshot.Diagnostic = fmt.Sprintf("Apple container DNS domain %s is not configured; run machctl container dns enable", dnsDomain)
		} else {
			output, err = run(ctx, "system", "property", "list", "--format", "json")
			if err != nil {
				return Snapshot{}, err
			}
			var properties struct {
				DNS struct {
					Domain string `json:"domain"`
				} `json:"dns"`
			}
			if err := json.Unmarshal(output, &properties); err != nil {
				return Snapshot{}, fmt.Errorf("decode Apple container properties: %w", err)
			}
			snapshot.DefaultDNSDomain = properties.DNS.Domain
			switch snapshot.DefaultDNSDomain {
			case dnsDomain:
			case "":
				snapshot.Diagnostic = fmt.Sprintf("Apple container DNS domain %s exists but is not the default domain, so container names do not resolve on the host; run machctl container dns enable", dnsDomain)
			default:
				snapshot.Diagnostic = fmt.Sprintf("Apple container DNS domain %s exists but the default domain is %s, so container names do not resolve on the host; run machctl container dns enable --force", dnsDomain, snapshot.DefaultDNSDomain)
			}
		}
	}
	return snapshot, nil
}

func compatibleVersion(actual, minimum string) (bool, error) {
	parse := func(label, value string) ([3]uint64, error) {
		var result [3]uint64
		parts := strings.Split(strings.TrimPrefix(value, "v"), ".")
		if len(parts) != len(result) {
			return result, fmt.Errorf("%s Apple container version %q is not stable SemVer", label, value)
		}
		for index, part := range parts {
			if part == "" || len(part) > 1 && part[0] == '0' {
				return result, fmt.Errorf("%s Apple container version %q is not stable SemVer", label, value)
			}
			parsed, err := strconv.ParseUint(part, 10, 64)
			if err != nil {
				return result, fmt.Errorf("%s Apple container version %q is not stable SemVer", label, value)
			}
			result[index] = parsed
		}
		return result, nil
	}
	want, err := parse("minimum", minimum)
	if err != nil {
		return false, err
	}
	got, err := parse("reported", actual)
	if err != nil {
		return false, err
	}
	if got[0] != want[0] {
		return false, nil
	}
	for index := range got {
		if got[index] != want[index] {
			return got[index] > want[index], nil
		}
	}
	return true, nil
}

func SetRunning(ctx context.Context, wantRunning bool) (Snapshot, error) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return Snapshot{}, ErrUnavailable
	}
	executable, err := executableFinder()
	if err != nil {
		return Snapshot{}, err
	}
	run := containerRunner(executable)
	inspect := func(ctx context.Context) (Snapshot, error) { return inspectEngine(ctx, run, false) }
	return setRunning(ctx, wantRunning, inspect, run, waitContext)
}

func setRunning(ctx context.Context, wantRunning bool, inspect func(context.Context) (Snapshot, error), run func(context.Context, ...string) ([]byte, error), wait func(context.Context, time.Duration) error) (Snapshot, error) {
	current, err := inspect(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if !current.Compatible || (current.State == "running") == wantRunning {
		return current, nil
	}
	args := []string{"system", "stop"}
	if wantRunning {
		args = []string{"system", "start", "--enable-kernel-install", "--timeout", "45"}
	}
	if _, err := run(ctx, args...); err != nil {
		return Snapshot{}, err
	}
	poll, cancel := context.WithTimeout(ctx, transitionTimeout)
	defer cancel()
	last := current
	var lastErr error
	for poll.Err() == nil {
		last, lastErr = inspect(poll)
		if lastErr == nil && last.Compatible && (last.State == "running") == wantRunning {
			return last, nil
		}
		if lastErr == nil && !last.Compatible {
			return last, errors.New("Apple container became incompatible during state transition")
		}
		if err := wait(poll, pollInterval); err != nil {
			break
		}
	}
	desired := "stopped"
	if wantRunning {
		desired = "running"
	}
	diagnostic := last.Diagnostic
	if lastErr != nil {
		diagnostic = lastErr.Error()
	}
	return last, fmt.Errorf("Apple container did not become %s before the transition deadline (last state %q: %s): %w", desired, last.State, diagnostic, poll.Err())
}

func waitContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func executableRunner(executable string) func(context.Context, ...string) ([]byte, error) {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		return runExecutable(ctx, executable, args...)
	}
}

func runExecutable(ctx context.Context, executable string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, executable, args...)
	out, err := command.Output()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if failure, ok := err.(*exec.ExitError); ok {
		return out, fmt.Errorf("container %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(failure.Stderr)))
	}
	return out, err
}
