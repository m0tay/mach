package applecontainer

import (
	"context"
	"crypto/sha256"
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

func TestP13FindExecutableErrors(t *testing.T) {
	regular := func(string) (os.FileInfo, error) { return os.Stat(filepath.Join(t.TempDir(), "missing")) }
	for _, tc := range []struct {
		name string
		stat func(string) (os.FileInfo, error)
		path string
		look func(string) (string, error)
		want string
	}{
		{"bad fixed", func(string) (os.FileInfo, error) { return p13FileInfo{mode: 0o644}, nil }, "/x", func(string) (string, error) { return "", nil }, "not an executable"},
		{"stat failure", func(string) (os.FileInfo, error) { return nil, errors.New("permission") }, "/x", func(string) (string, error) { return "", nil }, "inspect Apple container executable"},
		{"path lookup failure", regular, "/x", func(string) (string, error) { return "", errors.New("lookup") }, "locate Apple container executable"},
		{"relative path", regular, "/x", func(string) (string, error) { return "container", nil }, "non-absolute"},
		{"path stat failure", regular, "/x", func(string) (string, error) { return "/chosen", nil }, "inspect Apple container executable on PATH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := findExecutable(func(string) string { return tc.path }, tc.stat, tc.look)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
		})
	}
	if _, err := findExecutable(func(string) string { return "/x" }, regular, func(string) (string, error) { return "", exec.ErrNotFound }); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("not found: %v", err)
	}
}

type p13FileInfo struct{ mode os.FileMode }

func (p13FileInfo) Name() string       { return "fixture" }
func (p13FileInfo) Size() int64        { return 1 }
func (p13FileInfo) Mode() os.FileMode  { return 0o644 }
func (p13FileInfo) ModTime() time.Time { return time.Time{} }
func (p13FileInfo) IsDir() bool        { return false }
func (p13FileInfo) Sys() any           { return nil }

func TestP13InspectErrors(t *testing.T) {
	for _, tc := range []struct {
		name, version, status string
		versionErr, statusErr bool
		want                  string
	}{
		{"version command", "", "", true, false, "version failed"},
		{"bad version json", "bad", "", false, false, "decode Apple container version"},
		{"no version", "", "", false, false, "no CLI version"},
		{"status json", "1.7.1", "bad", false, false, "decode Apple container status"},
		{"status command", "1.7.1", "", false, true, "status failed"},
		{"unknown status", "1.7.1", "broken", false, false, "unknown Apple container status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
				if args[1] == "version" {
					if tc.versionErr {
						return nil, errors.New("version failed")
					}
					if tc.version == "bad" {
						return []byte("{"), nil
					}
					if tc.version == "" {
						return []byte(`[]`), nil
					}
					return []byte(`[ {"appName":"container","version":"` + tc.version + `"} ]`), nil
				}
				if tc.status == "bad" {
					return []byte("{"), nil
				}
				if tc.statusErr {
					return []byte(`{"status":"running"}`), errors.New("status failed")
				}
				return []byte(`{"status":"` + tc.status + `"}`), nil
			}, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
		})
	}
}

func TestP13InspectClusterDecodeErrors(t *testing.T) {
	for _, bad := range []struct{ command, want string }{
		{"cluster", "decode Apple container clusters"},
		{"dns", "decode Apple container DNS domains"},
		{"property", "decode Apple container properties"},
	} {
		t.Run(bad.command, func(t *testing.T) {
			_, err := inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
				switch {
				case args[1] == "version":
					return []byte(`[{"appName":"container","version":"1.7.1"}]`), nil
				case args[1] == "status":
					return []byte(`{"status":"running"}`), nil
				case args[0] == "cluster":
					if bad.command == "cluster" {
						return []byte("{"), nil
					}
					return []byte(`[]`), nil
				case args[1] == "dns":
					if bad.command == "dns" {
						return []byte("{"), nil
					}
					return []byte(`["container.mach.local"]`), nil
				default:
					if bad.command == "property" {
						return []byte("{"), nil
					}
					return []byte(`{"dns":{"domain":"container.mach.local"}}`), nil
				}
			}, true)
			if err == nil || !strings.Contains(err.Error(), bad.want) {
				t.Fatalf("error=%v, want %q", err, bad.want)
			}
		})
	}
}

func TestP13SetRunningBranches(t *testing.T) {
	if got, err := setRunning(t.Context(), true, func(context.Context) (Snapshot, error) { return Snapshot{}, errors.New("inspect") }, nil, nil); err == nil || got.State != "" {
		t.Fatalf("inspect branch: %+v %v", got, err)
	}
	current := Snapshot{Compatible: false, State: "stopped"}
	if got, err := setRunning(t.Context(), true, func(context.Context) (Snapshot, error) { return current, nil }, nil, nil); err != nil || got.State != current.State || got.Compatible != current.Compatible {
		t.Fatalf("incompatible: %+v %v", got, err)
	}
	current = Snapshot{Compatible: true, State: "stopped"}
	if _, err := setRunning(t.Context(), true, func(context.Context) (Snapshot, error) { return current, nil }, func(context.Context, ...string) ([]byte, error) { return nil, errors.New("run") }, nil); err == nil {
		t.Fatal("run error was ignored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := setRunning(ctx, true, func(context.Context) (Snapshot, error) { return current, nil }, func(context.Context, ...string) ([]byte, error) { return nil, nil }, func(context.Context, time.Duration) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("deadline: %v", err)
	}
	_, err = setRunning(t.Context(), true, func(context.Context) (Snapshot, error) { return current, nil }, func(context.Context, ...string) ([]byte, error) { return nil, nil }, func(context.Context, time.Duration) error { return errors.New("wait") })
	if err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("wait deadline: %v", err)
	}
}

func TestP13RunExecutable(t *testing.T) {
	if out, err := runExecutable(t.Context(), "/bin/echo", "hello"); err != nil || strings.TrimSpace(string(out)) != "hello" {
		t.Fatalf("echo: %q %v", out, err)
	}
	if _, err := runExecutable(t.Context(), "/bin/sh", "-c", "echo bad >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("stderr error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runExecutable(ctx, "/bin/sleep", "1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestP13SetupAndSignatureBranches(t *testing.T) {
	oldSig, oldInstall := installerCommandRunner, installerRunner
	t.Cleanup(func() { installerCommandRunner, installerRunner = oldSig, oldInstall })
	installerCommandRunner = func(context.Context, string, ...string) ([]byte, error) { return []byte("wrong signer"), nil }
	if err := verifySignature(t.Context(), "x", "identity"); err == nil || !strings.Contains(err.Error(), "signer differs") {
		t.Fatalf("signature identity: %v", err)
	}
	installerCommandRunner = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if strings.Contains(name, "pkgutil") {
			return []byte("1. identity"), nil
		}
		return []byte("trust failed"), errors.New("assessment")
	}
	if err := verifySignature(t.Context(), "x", "identity"); err == nil || !strings.Contains(err.Error(), "assess") {
		t.Fatalf("trust: %v", err)
	}
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.WriteFile(source, []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stagePackage(t.Context(), dependency{PackageBytes: 4, SHA256: "00"}, source, filepath.Join(root, "out")); err == nil {
		t.Fatal("accepted bad package")
	}
	if err := stagePackage(t.Context(), dependency{PackageBytes: 4, SHA256: "00"}, filepath.Join(root, "missing"), filepath.Join(root, "out2")); err == nil {
		t.Fatal("accepted missing source")
	}
	payload := []byte("fixture package")
	pin := dependency{PackageBytes: int64(len(payload)), SHA256: fmt.Sprintf("%x", sha256.Sum256(payload))}
	staged := filepath.Join(root, "staged")
	if err := stagePackage(t.Context(), pin, source, staged); err == nil {
		t.Fatal("source did not fail its locked hash")
	}
}

func TestP13WriteConfigModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.toml")
	if err := writeConfig(path, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "x" {
		t.Fatalf("config: %q %v", got, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeConfig(path, []byte("y")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestP13ConfigPathAndDNSBranches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if path, err := ConfigPath(); err != nil || !strings.HasSuffix(path, filepath.Join(".config", "container", "config.toml")) {
		t.Fatalf("config path=%q err=%v", path, err)
	}
	base := Snapshot{Compatible: true, State: "stopped"}
	if err := configureDNS(t.Context(), true, false, filepath.Join(t.TempDir(), "config.toml"), "container", func(context.Context) (Snapshot, error) { return Snapshot{}, errors.New("inspect") }, nil, nil, nil, io.Discard); err == nil || err.Error() != "inspect" {
		t.Fatalf("inspect error=%v", err)
	}
	if err := configureDNS(t.Context(), true, false, filepath.Join(t.TempDir(), "config.toml"), "container", func(context.Context) (Snapshot, error) { return Snapshot{Diagnostic: "bad"}, nil }, nil, nil, nil, io.Discard); err == nil || err.Error() != "bad" {
		t.Fatalf("incompatible=%v", err)
	}
	badParent := filepath.Join(t.TempDir(), "config")
	bad := filepath.Join(badParent, "config.toml")
	if err := os.WriteFile(badParent, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := configureDNS(t.Context(), true, false, bad, "container", func(context.Context) (Snapshot, error) { return base, nil }, nil, nil, nil, io.Discard); err == nil {
		t.Fatal("directory write unexpectedly succeeded")
	}
	if err := configureDNS(t.Context(), true, false, filepath.Join(t.TempDir(), "c.toml"), "container", func(context.Context) (Snapshot, error) { return Snapshot{Compatible: true, State: "running"}, nil }, func(context.Context, ...string) ([]byte, error) { return []byte("{"), nil }, func(context.Context, []string, []byte) error { return nil }, func(context.Context, time.Duration) error { return nil }, io.Discard); err == nil || !strings.Contains(err.Error(), "decode Apple container DNS") {
		t.Fatalf("bad list=%v", err)
	}
	var calls [][]string
	states := []Snapshot{{Compatible: true, State: "running"}, {Compatible: true, State: "running"}, {Compatible: true, State: "running"}, {Compatible: true, State: "stopped"}, {Compatible: true, State: "stopped"}, {Compatible: true, State: "running"}}
	inspect := func(context.Context) (Snapshot, error) { v := states[0]; states = states[1:]; return v, nil }
	run := func(context.Context, ...string) ([]byte, error) { return []byte(`[]`), nil }
	sudo := func(_ context.Context, argv []string, _ []byte) error { calls = append(calls, argv); return nil }
	out := new(strings.Builder)
	if err := configureDNS(t.Context(), true, false, filepath.Join(t.TempDir(), "c.toml"), "container", inspect, run, sudo, func(context.Context, time.Duration) error { return nil }, out); err != nil {
		t.Fatalf("restart config=%v", err)
	}
	if !strings.Contains(out.String(), "DNS enabled") || len(calls) != 1 {
		t.Fatalf("output=%q calls=%v", out, calls)
	}
	// A printed sudo command is a successful pending operation, with no restart.
	out.Reset()
	calls = nil
	if err := configureDNS(t.Context(), false, false, filepath.Join(t.TempDir(), "c.toml"), "container", func(context.Context) (Snapshot, error) { return base, nil }, run, func(context.Context, []string, []byte) error { return ErrPrinted }, func(context.Context, time.Duration) error { return nil }, out); err != nil || !strings.Contains(out.String(), "pending") {
		t.Fatalf("pending=%v output=%q", err, out)
	}
}
