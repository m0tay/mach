package applecontainer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func u11Dependency(t *testing.T, payload string) {
	t.Helper()
	old := dependencyJSON
	pin := dependency{PackageBytes: int64(len(payload)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(payload))), InstallerIdentity: "U11", MinimumVersion: "1.0.0"}
	dependencyJSON, _ = json.Marshal(pin)
	t.Cleanup(func() { dependencyJSON = old })
}

func TestU11SetupStagesVerifiesAndInstalls(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	payload := "signed package"
	u11Dependency(t, payload)
	source := filepath.Join(t.TempDir(), "source.pkg")
	if err := os.WriteFile(source, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	oldCommand := installerCommandRunner
	var commands [][]string
	installerCommandRunner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		commands = append(commands, append([]string{name}, args...))
		if name == "/usr/sbin/pkgutil" {
			return []byte("1. U11\n"), nil
		}
		return nil, nil
	}
	t.Cleanup(func() { installerCommandRunner = oldCommand })
	var out bytes.Buffer
	if err := Setup(t.Context(), source, true, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Verified Apple container 1.0.0 installer.\n" || len(commands) != 2 {
		t.Fatalf("output=%q commands=%v", out.String(), commands)
	}
	var installed string
	oldInstaller := installerRunner
	installerRunner = func(_ context.Context, _ io.Reader, out, _ io.Writer, target string) error {
		installed = target
		_, _ = io.WriteString(out, "installed")
		return nil
	}
	t.Cleanup(func() { installerRunner = oldInstaller })
	out.Reset()
	if err := Setup(t.Context(), source, false, strings.NewReader(""), &out, io.Discard); err != nil || installed == "" || !strings.Contains(out.String(), "Verified") {
		t.Fatalf("install: %v output=%q target=%q", err, out.String(), installed)
	}
}

func TestU11SetupVerificationErrors(t *testing.T) {
	payload := "payload"
	u11Dependency(t, payload)
	source := filepath.Join(t.TempDir(), "source.pkg")
	if err := os.WriteFile(source, []byte(payload+"bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Setup(t.Context(), source, true, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted bad package")
	}
	old := installerCommandRunner
	installerCommandRunner = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		return []byte("wrong"), errors.New(name)
	}
	t.Cleanup(func() { installerCommandRunner = old })
	if err := verifySignature(t.Context(), "x", "U11"); err == nil || !strings.Contains(err.Error(), "check Apple installer signature") {
		t.Fatalf("signature error = %v", err)
	}
}

func TestU11InspectAndDNSErrorBranches(t *testing.T) {
	if _, err := inspectEngine(t.Context(), func(context.Context, ...string) ([]byte, error) { return []byte("{"), nil }, false); err == nil {
		t.Fatal("accepted malformed version")
	}
	if _, err := inspectEngine(t.Context(), func(context.Context, ...string) ([]byte, error) {
		return []byte(`[{"appName":"other","version":"1.0.0"}]`), nil
	}, false); err == nil {
		t.Fatal("accepted version without container")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	inspect := func(context.Context) (Snapshot, error) { return Snapshot{Compatible: false, Diagnostic: "old"}, nil }
	if err := configureDNS(t.Context(), true, false, path, "/bin/container", inspect, nil, func(context.Context, []string, []byte) error { return nil }, nil, io.Discard); err == nil || err.Error() != "old" {
		t.Fatalf("incompatible DNS = %v", err)
	}
	if err := writeConfig(filepath.Join(t.TempDir(), "nested", "config"), []byte("x")); err != nil {
		t.Fatal(err)
	}
}

func TestU11InspectMatrix(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		err  error
		want string
	}{
		{"run error", nil, errors.New("failed"), ""},
		{"status malformed", []byte(`[{"appName":"container","version":"1.7.1"}]`), nil, ""},
		{"unknown status", []byte(`[{"appName":"container","version":"1.7.1"}]`), nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, err := inspectEngine(t.Context(), func(context.Context, ...string) ([]byte, error) {
				calls++
				if tc.err != nil {
					return nil, tc.err
				}
				if calls == 1 {
					return tc.data, nil
				}
				if tc.name == "status malformed" {
					return []byte("{"), nil
				}
				return []byte(`{"status":"paused"}`), nil
			}, false)
			if err == nil {
				t.Fatal("accepted invalid engine response")
			}
		})
	}
	_, err := inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
		if args[1] == "version" {
			return []byte(`[{"appName":"container","version":"1.7.1"}]`), nil
		}
		return []byte(`{"status":"running"}`), errors.New("status failed")
	}, false)
	if err == nil {
		t.Fatal("accepted running status failure")
	}
	_, err = inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
		if args[1] == "version" {
			return []byte(`[{"appName":"container","version":"1.7.1"}]`), nil
		}
		return []byte(`{"status":"not running"}`), errors.New("not running")
	}, false)
	if err != nil {
		t.Fatalf("accepted stopped status error: %v", err)
	}
}

func TestU11SetRunningAndExecutableBranches(t *testing.T) {
	current := Snapshot{Compatible: true, State: "running"}
	if got, err := setRunning(t.Context(), true, func(context.Context) (Snapshot, error) { return current, nil }, nil, nil); err != nil || got.State != current.State || !got.Compatible {
		t.Fatalf("no-op = %+v %v", got, err)
	}
	if got, err := setRunning(t.Context(), false, func(context.Context) (Snapshot, error) { return Snapshot{Diagnostic: "old"}, nil }, nil, nil); err != nil || got.Diagnostic != "old" {
		t.Fatalf("incompatible = %+v %v", got, err)
	}
	if _, err := setRunning(t.Context(), false, func(context.Context) (Snapshot, error) { return current, nil }, func(context.Context, ...string) ([]byte, error) { return nil, errors.New("command") }, nil); err == nil {
		t.Fatal("accepted command failure")
	}
	if _, err := findExecutable(func(string) string { return "/bin" }, func(string) (os.FileInfo, error) { return nil, errors.New("stat") }, nil); err == nil {
		t.Fatal("accepted stat failure")
	}
	if _, err := findExecutable(func(string) string { return "/bin" }, func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }, func(string) (string, error) { return "relative", nil }); err == nil {
		t.Fatal("accepted relative PATH executable")
	}
	if _, err := findExecutable(func(string) string { return "/bin" }, func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }, func(string) (string, error) { return "", exec.ErrNotFound }); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing executable = %v", err)
	}
}

func TestU11PublicWrappersUseFakeContainer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldFinder, oldRunner := executableFinder, containerRunner
	executableFinder = func() (string, error) { return "/fixture/container", nil }
	containerRunner = func(string) func(context.Context, ...string) ([]byte, error) {
		return func(_ context.Context, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "system version --format json":
				return []byte(`[{"appName":"container","version":"1.7.1"}]`), nil
			case "system status --format json":
				return []byte(`{"status":"running"}`), nil
			case "system dns list --format json":
				return []byte(`[]`), nil
			default:
				return nil, nil
			}
		}
	}
	t.Cleanup(func() { executableFinder, containerRunner = oldFinder, oldRunner })
	if snapshot, err := Inspect(t.Context(), false); err != nil || !snapshot.Compatible || snapshot.State != "running" {
		t.Fatalf("Inspect = %+v, %v", snapshot, err)
	}
	if snapshot, err := SetRunning(t.Context(), true); err != nil || snapshot.State != "running" {
		t.Fatalf("SetRunning = %+v, %v", snapshot, err)
	}
	config := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(config, []byte("[dns]\ndomain = \"container.mach.local\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := ConfigureDNS(t.Context(), true, false, config, func(context.Context, []string, []byte) error { return nil }, &out); err != nil {
		t.Fatalf("ConfigureDNS = %v", err)
	}
	if _, err := ConfigPath(); err != nil {
		t.Fatal(err)
	}
}

func TestU11RemainingEngineAndSetupBranches(t *testing.T) {
	if err := waitContext(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitContext(ctx, time.Hour); err == nil {
		t.Fatal("wait ignored cancellation")
	}
	script := filepath.Join(t.TempDir(), "container")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ok\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := runExecutable(t.Context(), script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("run executable = %q %v", out, err)
	}
	if _, err := runExecutable(t.Context(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing executable succeeded")
	}
	if out, err := executableRunner(script)(t.Context(), "x"); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("runner result = %q %v", out, err)
	}

	u11Dependency(t, "payload")
	clusterRun := func(_ context.Context, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "system version --format json":
			return []byte(`[{"appName":"container","version":"1.7.1"}]`), nil
		case "system status --format json":
			return []byte(`{"status":"running"}`), nil
		case "cluster list --format json":
			return []byte("{"), nil
		default:
			return nil, nil
		}
	}
	if _, err := inspectEngine(t.Context(), clusterRun, true); err == nil {
		t.Fatal("accepted malformed clusters")
	}

	source := filepath.Join(t.TempDir(), "source.pkg")
	if err := os.WriteFile(source, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := installerCommandRunner
	installerCommandRunner = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if name == "/usr/sbin/pkgutil" {
			return []byte("1. wrong\n"), nil
		}
		return nil, errors.New("assessment")
	}
	t.Cleanup(func() { installerCommandRunner = old })
	if err := Setup(t.Context(), source, true, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted wrong signer")
	}
	installerCommandRunner = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if name == "/usr/sbin/pkgutil" {
			return []byte("1. U11\n"), nil
		}
		return nil, errors.New("assessment")
	}
	if err := Setup(t.Context(), source, true, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "assess Apple installer trust") {
		t.Fatalf("assessment error = %v", err)
	}
}
