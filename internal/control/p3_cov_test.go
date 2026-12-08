package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestP3ImportDescriptorAndSourceErrors(t *testing.T) {
	t.Run("descriptor", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			data string
			json bool
			want string
		}{
			{"missing", "", false, "no machine descriptor"},
			{"malformed", "[", false, "parse"},
			{"incomplete", "id: only-id\n", false, "incomplete"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				if tc.data != "" {
					name := "machine.yaml"
					if tc.json {
						name = "machine.json"
					}
					if err := os.WriteFile(filepath.Join(dir, name), []byte(tc.data), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				_, _, _, err := readDockerImportDescriptor(dir)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want %q", err, tc.want)
				}
			})
		}
	})

	t.Run("json", func(t *testing.T) {
		dir := t.TempDir()
		machine := legacy.Machine{ID: "json-id", Config: legacy.MachineConfig{Name: "mach-system"}, State: legacy.RecordedState{Name: "stopped"}}
		data, err := json.Marshal(machine)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "machine.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, name, gotData, err := readDockerImportDescriptor(dir)
		if err != nil || name != "machine.json" || got.ID != machine.ID || !bytes.Equal(gotData, data) {
			t.Fatalf("descriptor = %#v, %q, %v", got, name, err)
		}
	})
	t.Run("open-json", func(t *testing.T) {
		dir := t.TempDir()
		machine := legacy.Machine{ID: "json-id", Config: legacy.MachineConfig{Name: "mach-system"}, State: legacy.RecordedState{Name: "stopped"}}
		data, err := json.Marshal(machine)
		if err != nil {
			t.Fatal(err)
		}
		p3WriteFile(t, dir, "machine.json", data)
		p3WriteFile(t, dir, "disk.raw", make([]byte, 512))
		opened, err := openDockerImportSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer opened.close()
		if opened.descriptorName != "machine.json" || opened.machine.ID != machine.ID {
			t.Fatalf("opened JSON source = %#v", opened)
		}
	})

	t.Run("source", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			setup func(t *testing.T, dir string)
			want  string
		}{
			{"missing", func(_ *testing.T, _ string) {}, "real directory"},
			{"file", func(t *testing.T, dir string) {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				p3WriteFile(t, dir, "x", []byte("x"))
			}, "no machine descriptor"},
			{"symlink", func(t *testing.T, dir string) {
				target := t.TempDir()
				if err := os.Symlink(target, dir); err != nil {
					t.Fatal(err)
				}
			}, "real directory"},
			{"no-descriptor", func(_ *testing.T, dir string) { _ = os.MkdirAll(dir, 0o700) }, "no machine descriptor"},
			{"bad-descriptor", func(t *testing.T, dir string) {
				_ = os.MkdirAll(dir, 0o700)
				p3WriteFile(t, dir, "machine.yaml", []byte("["))
			}, "parse"},
			{"missing-disk", func(t *testing.T, dir string) {
				_ = os.MkdirAll(dir, 0o700)
				p3WriteFile(t, dir, "machine.yaml", p3MachineYAML(t))
			}, "open Docker import disk"},
			{"bad-disk", func(t *testing.T, dir string) {
				_ = os.MkdirAll(dir, 0o700)
				p3WriteFile(t, dir, "machine.yaml", p3MachineYAML(t))
				p3WriteFile(t, dir, "disk.raw", []byte("bad"))
			}, "aligned"},
			{"empty-efi", func(t *testing.T, dir string) {
				_ = os.MkdirAll(dir, 0o700)
				p3WriteFile(t, dir, "machine.yaml", p3MachineYAML(t))
				p3WriteFile(t, dir, "disk.raw", make([]byte, 512))
				p3WriteFile(t, dir, "efi_vars.bin", nil)
			}, "EFI state"},
			{"incomplete", func(t *testing.T, dir string) {
				_ = os.MkdirAll(dir, 0o700)
				p3WriteFile(t, dir, "machine.yaml", []byte("id: only-id\n"))
			}, "incomplete"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), "source")
				tc.setup(t, dir)
				got, err := openDockerImportSource(dir)
				if got != nil {
					got.close()
				}
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want %q", err, tc.want)
				}
			})
		}
	})
	t.Run("descriptor-read-error", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "machine.yaml"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := readDockerImportDescriptor(dir); err == nil {
			t.Fatal("directory descriptor accepted")
		}
	})
}

func TestP3ImportCopyAndDigest(t *testing.T) {
	t.Run("fallback-copy", func(t *testing.T) {
		dir := t.TempDir()
		sourcePath := filepath.Join(dir, "source")
		data := bytes.Repeat([]byte("mach"), 256)
		p3WriteFile(t, dir, "source", data)
		source, err := os.Open(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		oldClone := cloneOpenFile
		cloneOpenFile = func(*os.File, string) error { return unix.EXDEV }
		t.Cleanup(func() { cloneOpenFile = oldClone })
		gotDigest, err := copyOpenFile(t.Context(), source, filepath.Join(dir, "copy"))
		if err != nil {
			t.Fatal(err)
		}
		copied, err := os.ReadFile(filepath.Join(dir, "copy"))
		if err != nil || !bytes.Equal(copied, data) || gotDigest != digestBytes(data) {
			t.Fatalf("copy = %d bytes, digest %q, error %v", len(copied), gotDigest, err)
		}
	})

	t.Run("copy-errors", func(t *testing.T) {
		dir := t.TempDir()
		sourcePath := filepath.Join(dir, "source")
		p3WriteFile(t, dir, "source", []byte("source"))
		source, err := os.Open(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		if _, err := copyOpenFile(context.Background(), source, filepath.Join(dir, "missing", "copy")); err == nil {
			t.Fatal("copy into missing directory succeeded")
		}
		p3WriteFile(t, dir, "not-a-directory", []byte("block"))
		if _, err := copyOpenFile(t.Context(), source, filepath.Join(dir, "not-a-directory", "copy")); err == nil {
			t.Fatal("copy through regular file succeeded")
		}
		p3WriteFile(t, dir, "existing", []byte("old"))
		if _, err := copyOpenFile(t.Context(), source, filepath.Join(dir, "existing")); !errors.Is(err, os.ErrExist) {
			t.Fatalf("existing target error = %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := copyOpenFile(ctx, source, filepath.Join(dir, "cancelled")); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled copy error = %v", err)
		}
		oldClone := cloneOpenFile
		cloneOpenFile = func(*os.File, string) error { return errors.New("clone failed") }
		t.Cleanup(func() { cloneOpenFile = oldClone })
		if _, err := copyOpenFile(t.Context(), source, filepath.Join(dir, "clone-error")); err == nil || err.Error() != "clone failed" {
			t.Fatalf("clone error = %v", err)
		}
		closed, err := os.Open(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		closed.Close()
		cloneOpenFile = func(*os.File, string) error { return unix.EXDEV }
		target := filepath.Join(dir, "closed-source")
		if _, err := copyOpenFile(t.Context(), closed, target); err == nil {
			t.Fatal("closed source copied")
		}
		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed copy left target: %v", err)
		}
	})
	t.Run("clone-copy", func(t *testing.T) {
		dir := t.TempDir()
		data := []byte("clone data")
		p3WriteFile(t, dir, "source", data)
		source, err := os.Open(filepath.Join(dir, "source"))
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		oldClone := cloneOpenFile
		cloneOpenFile = func(source *os.File, target string) error {
			contents, err := os.ReadFile(source.Name())
			if err != nil {
				return err
			}
			return os.WriteFile(target, contents, 0o600)
		}
		t.Cleanup(func() { cloneOpenFile = oldClone })
		if got, err := copyOpenFile(t.Context(), source, filepath.Join(dir, "clone")); err != nil || got != digestBytes(data) {
			t.Fatalf("clone copy = %q, %v", got, err)
		}
	})

	t.Run("helpers", func(t *testing.T) {
		var hash bytes.Buffer
		if err := hashZeroRange(t.Context(), &hash, 5, make([]byte, 2)); err != nil || !bytes.Equal(hash.Bytes(), make([]byte, 5)) {
			t.Fatalf("zero hash = %v, %v", hash.Bytes(), err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := hashZeroRange(ctx, &hash, 1, make([]byte, 1)); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled zero hash = %v", err)
		}
		if got := digestBytes([]byte("mach")); len(got) != 64 {
			t.Fatalf("digest length = %d", len(got))
		}
	})
}

func TestP3ImportPathAndFileRules(t *testing.T) {
	root := t.TempDir()
	if got, err := safeImportMachinesRoot(root, ""); err != nil || got != filepath.Join(root, "machines") {
		t.Fatalf("default machines root = %q, %v", got, err)
	}
	for _, configured := range []string{filepath.Join(root, "other"), filepath.Join(root, "machines", "..", "other"), "relative"} {
		if _, err := safeImportMachinesRoot(root, configured); err == nil {
			t.Fatalf("unsafe machines root %q accepted", configured)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "machines"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := safeImportMachinesRoot(root, link); err == nil {
		t.Fatal("symlink machines root accepted")
	}

	dir := t.TempDir()
	valid := filepath.Join(dir, "valid")
	p3WriteFile(t, dir, "valid", []byte("valid"))
	for _, tc := range []struct {
		name    string
		path    string
		aligned bool
		want    bool
	}{
		{"valid", valid, false, true},
		{"missing", filepath.Join(dir, "missing"), false, false},
		{"empty", filepath.Join(dir, "empty"), false, false},
		{"unaligned", filepath.Join(dir, "unaligned"), true, false},
		{"directory", dir, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "empty" {
				p3WriteFile(t, dir, "empty", nil)
			}
			if tc.name == "unaligned" {
				p3WriteFile(t, dir, "unaligned", []byte("x"))
			}
			err := validateImportRegularFile(tc.path, tc.aligned)
			if (err == nil) != tc.want {
				t.Fatalf("error = %v, want valid=%t", err, tc.want)
			}
		})
	}
	if err := os.Symlink(valid, filepath.Join(dir, "file-link")); err != nil {
		t.Fatal(err)
	}
	if err := validateImportRegularFile(filepath.Join(dir, "file-link"), false); err == nil {
		t.Fatal("symlink regular file accepted")
	}

	if !pathsOverlap(root, filepath.Join(root, "machines", "mach-system")) || pathsOverlap(root, t.TempDir()) {
		t.Fatal("pathsOverlap returned an incorrect result")
	}
	if _, err := realDirectoryWithoutSymlinks(filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing import directory accepted")
	}
	filePath := filepath.Join(root, "not-a-directory")
	p3WriteFile(t, root, filepath.Base(filePath), []byte("file"))
	if _, err := realDirectoryWithoutSymlinks(filePath); err == nil {
		t.Fatal("regular file accepted as import directory")
	}
	if err := os.Mkdir(filepath.Join(root, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := realDirectoryWithoutSymlinks(filepath.Join(root, "real")); err != nil || got != filepath.Join(root, "real") {
		t.Fatalf("real directory = %q, %v", got, err)
	}
}

func TestP3ImportStoppedAndDigestErrors(t *testing.T) {
	source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "stopped"})
	opened, err := openDockerImportSource(source)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.close()
	if err := ensureDockerImportStopped(opened, legacy.Machine{State: legacy.RecordedState{Name: "running"}}); err == nil {
		t.Fatal("running import accepted")
	}
	if err := ensureDockerImportStopped(opened, legacy.Machine{State: legacy.RecordedState{Name: "stopped"}}); err != nil {
		t.Fatal(err)
	}
	if err := ensureDockerImportStopped(opened, legacy.Machine{PID: uint32(os.Getpid()), State: legacy.RecordedState{Name: "stopped"}}); err == nil {
		t.Fatal("active descriptor PID accepted")
	}
	p3WriteFile(t, source, "pid", []byte("not-a-pid"))
	if err := ensureDockerImportStopped(opened, legacy.Machine{State: legacy.RecordedState{Name: "stopped"}}); err == nil {
		t.Fatal("invalid pid accepted")
	}

	filePath := filepath.Join(t.TempDir(), "digest")
	p3WriteFile(t, filepath.Dir(filePath), filepath.Base(filePath), []byte("digest"))
	if got, err := digestFile(t.Context(), filePath); err != nil || got != digestBytes([]byte("digest")) {
		t.Fatalf("digest file = %q, %v", got, err)
	}
	file, err := os.Open(filePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if got, err := digestOpenFile(t.Context(), file); err != nil || got != digestBytes([]byte("digest")) {
		t.Fatalf("open digest = %q, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := digestFile(ctx, filePath); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled file digest = %v", err)
	}
	if _, err := digestOpenFile(ctx, file); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled open digest = %v", err)
	}
	closed, err := os.Open(filePath)
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	if _, err := digestOpenFile(t.Context(), closed); err == nil {
		t.Fatal("closed digest file accepted")
	}
	if status.Code(dockerImportError(codes.Internal, context.Canceled)) != codes.Canceled || status.Code(dockerImportError(codes.Internal, context.DeadlineExceeded)) != codes.DeadlineExceeded {
		t.Fatal("context import errors were not mapped")
	}
	if status.Code(dockerImportError(codes.DataLoss, errors.New("bad"))) != codes.DataLoss {
		t.Fatal("fallback import error was not mapped")
	}
}

func TestP3ImportDetectsEFIChange(t *testing.T) {
	root := canonicalTempDir(t)
	source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "stopped"})
	stubDockerImportSeed(t, nil)
	oldClone := cloneOpenFile
	cloneOpenFile = func(sourceFile *os.File, target string) error {
		if filepath.Base(target) == "efi_vars.bin" {
			if err := os.WriteFile(filepath.Join(source, "efi_vars.bin"), []byte("changed EFI"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return unix.EXDEV
	}
	t.Cleanup(func() { cloneOpenFile = oldClone })
	_, err := (&server{root: root, guestAgent: []byte("agent")}).ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source})
	if status.Code(err) != codes.Aborted || !strings.Contains(err.Error(), "EFI state changed") {
		t.Fatalf("EFI mutation error = %v", err)
	}
}

func TestP3ImportDetectsDiskCopyFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clone func(t *testing.T, source string, target string) error
		code  codes.Code
	}{
		{"copy-error", func(_ *testing.T, _, _ string) error { return errors.New("p3 disk copy") }, codes.Internal},
		{"source-change", func(t *testing.T, source, target string) error {
			if err := os.WriteFile(filepath.Join(source, "disk.raw"), make([]byte, 1024), 0o600); err != nil {
				t.Fatal(err)
			}
			return unix.EXDEV
		}, codes.Aborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := canonicalTempDir(t)
			source := writeDockerImportSource(t, "mach-system", legacy.RecordedState{Name: "stopped"})
			stubDockerImportSeed(t, nil)
			oldClone := cloneOpenFile
			cloneOpenFile = func(sourceFile *os.File, target string) error {
				return tc.clone(t, source, target)
			}
			t.Cleanup(func() { cloneOpenFile = oldClone })
			_, err := (&server{root: root, guestAgent: []byte("agent")}).ImportDocker(t.Context(), &api.ImportDockerRequest{SourceMachineDirectory: source})
			if status.Code(err) != tc.code {
				t.Fatalf("error = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestP3ImportLowLevelErrorBranches(t *testing.T) {
	if _, err := digestFile(t.Context(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing digest file accepted")
	}
	if err := hashZeroRange(t.Context(), &p3FailWriter{}, 1, []byte{0}); err == nil {
		t.Fatal("hash writer failure was ignored")
	}
	dir := t.TempDir()
	p3WriteFile(t, dir, "source", []byte("source"))
	p3WriteFile(t, dir, "destination", nil)
	source, err := os.Open(filepath.Join(dir, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	destination, err := os.OpenFile(filepath.Join(dir, "destination"), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err := copyDataRange(t.Context(), source, destination, 0, 6, &p3FailWriter{}, make([]byte, 8)); err == nil {
		t.Fatal("copy writer failure was ignored")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := copyDataRange(ctx, source, destination, 0, 1, io.Discard, make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("copy cancellation = %v", err)
	}
	if err := copyDataRange(t.Context(), source, destination, 0, 7, io.Discard, make([]byte, 8)); err == nil {
		t.Fatal("short source copy succeeded")
	}
	readOnly, err := os.Open(filepath.Join(dir, "destination"))
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDataRange(t.Context(), source, readOnly, 0, 1, io.Discard, make([]byte, 1)); err == nil {
		t.Fatal("read-only destination accepted")
	}
	readOnly.Close()
	if _, err := sparseCopyOpenFile(context.Background(), source, destination); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(dir, "empty-source")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	emptySource, err := os.Open(emptyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sparseCopyOpenFile(t.Context(), emptySource, destination); err != nil {
		t.Fatal(err)
	}
	emptySource.Close()
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	if _, err := sparseCopyOpenFile(ctx, source, destination); !errors.Is(err, context.Canceled) {
		t.Fatalf("sparse copy cancellation = %v", err)
	}

	directory, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := openatRegular(int(directory.Fd()), "nested"); err == nil {
		t.Fatal("directory accepted as regular import file")
	}
	if _, err := openatRegular(-1, "bad-fd"); err == nil {
		t.Fatal("invalid directory FD accepted")
	}
	if got := fileIdentityOf(nil); got != (importFileIdentity{}) || sameFileIdentity(importFileIdentity{}, importFileIdentity{}) {
		t.Fatalf("nil/zero file identity = %#v", got)
	}

	badRoot := t.TempDir()
	if err := p3WriteFileAsPath(filepath.Join(badRoot, "machines"), []byte("not a directory")); err != nil {
		t.Fatal(err)
	}
	if _, err := safeImportMachinesRoot(badRoot, ""); err == nil {
		t.Fatal("file machines root accepted")
	}
	symlinkRoot := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(symlinkRoot, "machines")); err != nil {
		t.Fatal(err)
	}
	if _, err := safeImportMachinesRoot(symlinkRoot, ""); err == nil {
		t.Fatal("symlink machines root accepted")
	}
	pidSource := writeDockerImportSource(t, "mach-docker", legacy.RecordedState{Name: "stopped"})
	pidOpened, err := openDockerImportSource(pidSource)
	if err != nil {
		t.Fatal(err)
	}
	p3WriteFile(t, pidSource, "pid", []byte(strings.Repeat("1", 64)))
	if err := ensureDockerImportStopped(pidOpened, pidOpened.machine); err == nil {
		t.Fatal("oversized PID file accepted")
	}
	pidOpened.close()
	aliasTarget := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(aliasTarget, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := realDirectoryWithoutSymlinks(filepath.Join(alias, "child")); err == nil {
		t.Fatal("symlinked directory ancestry accepted")
	}
}

func TestP3BackendStartupAndRelayStop(t *testing.T) {
	b := controllerDockerBackend{server: &server{}}
	if _, _, err := b.startGuest(t.Context(), &api.Machine{Id: "p3", System: true}); status.Code(err) != codes.Unavailable {
		t.Fatalf("startup error = %v", err)
	}
	oldGuest := dockerBackendStartGuest
	dockerBackendStartGuest = func(controllerDockerBackend, context.Context, *api.Machine) (guest.GuestServiceClient, func() error, error) {
		return nil, nil, errors.New("guest start")
	}
	t.Cleanup(func() { dockerBackendStartGuest = oldGuest })
	if err := b.Start(t.Context(), &api.Machine{Id: "p3"}); err == nil || !strings.Contains(err.Error(), "guest start") {
		t.Fatalf("backend start error = %v", err)
	}
	if err := b.Restart(t.Context(), &api.Machine{Id: "p3"}); err == nil || !strings.Contains(err.Error(), "guest start") {
		t.Fatalf("backend restart error = %v", err)
	}
	failedWorker := &managedWorker{
		done: make(chan struct{}), readyDone: make(chan struct{}),
		agentStartupTimedOut: true, machineID: "retry",
	}
	close(failedWorker.done)
	retryServer := &server{nativeWorkers: true, workers: workerRegistry{byID: map[string]*managedWorker{"retry": failedWorker}}}
	if _, _, err := (controllerDockerBackend{server: retryServer}).startGuest(t.Context(), &api.Machine{Id: "retry", System: true}); !errors.Is(err, errAgentStartupTimeout) {
		t.Fatalf("worker retry error = %v", err)
	}
	readyWorker := &managedWorker{done: make(chan struct{}), readyDone: make(chan struct{}), ready: true, machineID: "ready"}
	close(readyWorker.readyDone)
	readyServer := &server{nativeWorkers: true, workers: workerRegistry{byID: map[string]*managedWorker{"ready": readyWorker}}}
	if _, _, err := (controllerDockerBackend{server: readyServer}).startGuest(t.Context(), &api.Machine{Id: "ready", System: true}); err == nil {
		t.Fatal("guest client lookup unexpectedly succeeded")
	}
	if err := (controllerDockerBackend{server: readyServer}).Stop(t.Context(), &api.Machine{Id: "ready"}); err == nil {
		t.Fatal("running guest client lookup unexpectedly succeeded")
	}

	s := &server{}
	if err := s.stopManagedDockerRelay(t.Context()); err != nil {
		t.Fatal(err)
	}
	process := exec.Command("/bin/sh", "-c", "trap '' TERM; sleep 5")
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- process.Wait() }()
	s.dockerRelay = &managedDockerRelay{process: process.Process, done: done, logPath: "p3"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.stopManagedDockerRelay(ctx); status.Code(err) != codes.Canceled {
		t.Fatalf("cancelled relay stop = %v", err)
	}
	_ = process.Process.Kill()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relay process did not exit")
	}
	s.dockerRelay = nil

	process = exec.Command("/usr/bin/true")
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	done = make(chan error, 1)
	go func() { done <- process.Wait() }()
	s.dockerRelay = &managedDockerRelay{process: process.Process, done: done, logPath: "p3"}
	if err := s.stopManagedDockerRelay(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.dockerRelay != nil {
		t.Fatal("relay was not cleared")
	}
}

func TestP3RelayRootGuardsAndProxyError(t *testing.T) {
	if err := ServeDockerRelay(t.Context(), filepath.Join(t.TempDir(), "missing"), "machine", io.Discard); err == nil {
		t.Fatal("missing relay root accepted")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	defaultRoot := filepath.Join(home, ".mach")
	if err := os.MkdirAll(filepath.Join(defaultRoot, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if status.Code(ServeDockerRelay(t.Context(), defaultRoot, "machine", io.Discard)) != codes.FailedPrecondition {
		t.Fatal("default state root was not rejected")
	}
	if err := ServeManagedDockerRelay(t.Context(), filepath.Join(t.TempDir(), "missing"), "machine", io.Discard); err == nil {
		t.Fatal("missing managed relay root accepted")
	}
	fixtureRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fixtureRoot, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ServeDockerRelay(t.Context(), fixtureRoot, "machine", io.Discard); err == nil {
		t.Fatal("unreachable fixture controller accepted")
	}
	if err := ServeManagedDockerRelay(t.Context(), fixtureRoot, "machine", io.Discard); err == nil {
		t.Fatal("unreachable managed controller accepted")
	}

	left, right := net.Pipe()
	client := p10MachineClient(t, p3ProxyErrorFixture{})
	done := make(chan error, 1)
	go func() { done <- proxyMachineConnection(t.Context(), client, "p3", left, "tcp", "127.0.0.1:1") }()
	_ = right.Close()
	select {
	case err := <-done:
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("proxy error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("proxy did not return")
	}
}

type p3ProxyErrorFixture struct {
	api.UnimplementedMachineServiceServer
}

func (p3ProxyErrorFixture) Proxy(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse]) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	return status.Error(codes.Unavailable, "p3 proxy failed")
}

func p3WriteFile(t *testing.T, directory, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

type p3FailWriter struct{}

func (p3FailWriter) Write([]byte) (int, error) { return 0, errors.New("p3 writer failed") }

func p3WriteFileAsPath(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}

func p3MachineYAML(t *testing.T) []byte {
	t.Helper()
	data, err := yaml.Marshal(legacy.Machine{ID: "p3-id", Config: legacy.MachineConfig{Name: "mach-system"}, State: legacy.RecordedState{Name: "stopped"}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}
