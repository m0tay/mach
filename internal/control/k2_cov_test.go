package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func k2Raw(t *testing.T, directory, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func k2MachineServer(t *testing.T) *server {
	t.Helper()
	root := t.TempDir()
	image := k2Raw(t, root, "prepared.raw", bytes.Repeat([]byte("m"), 512))
	s := &server{root: root, guestAgent: []byte("agent")}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "fixture", Distro: "debian", Image: image, Isolated: true}); err != nil {
		t.Fatal(err)
	}
	return s
}

func k2ImportSource(t *testing.T, metadata string) string {
	t.Helper()
	directory := t.TempDir()
	k2Raw(t, directory, "disk.raw", bytes.Repeat([]byte("d"), 1024))
	if metadata != "" {
		k2Raw(t, directory, "disk.raw.mach-meta", []byte(metadata))
	}
	return filepath.Join(directory, "disk.raw")
}

func k2ValidEphemeralRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "templates", "debian"), 0o700); err != nil {
		t.Fatal(err)
	}
	k2Raw(t, root, "config.yaml", []byte("default_cpus: 1\n"))
	k2Raw(t, filepath.Join(root, "templates", "debian"), "template.json", []byte(`{"machine_id":"template-id","cpus":1,"memory_mib":64}`))
	k2Raw(t, filepath.Join(root, "templates", "debian"), "disk.raw", bytes.Repeat([]byte("x"), 512))
	return root
}

func TestK2MachineFileHelpers(t *testing.T) {
	root := t.TempDir()
	source := k2Raw(t, root, "source", []byte("copy"))
	if err := cloneOrCopy(filepath.Join(root, "missing"), filepath.Join(root, "target")); err == nil {
		t.Fatal("missing clone source accepted")
	}
	if err := os.WriteFile(filepath.Join(root, "target"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cloneOrCopy(source, filepath.Join(root, "target")); err == nil {
		t.Fatal("existing clone target accepted")
	}

	path := filepath.Join(root, "atomic")
	if err := writeAtomic(path, []byte("new"), 0o640); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new" {
		t.Fatalf("atomic data=%q err=%v", data, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("atomic mode=%v err=%v", info.Mode(), err)
	}
	if err := writeAtomic(filepath.Join(root, "missing", "atomic"), []byte("x"), 0o600); err == nil {
		t.Fatal("atomic write below missing directory succeeded")
	}
	if err := os.Mkdir(filepath.Join(root, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(filepath.Join(root, "directory"), []byte("x"), 0o600); err == nil {
		t.Fatal("atomic directory replacement succeeded")
	}
}

func TestK2CreateManagedBranches(t *testing.T) {
	root := t.TempDir()
	image := k2Raw(t, root, "prepared.raw", bytes.Repeat([]byte("i"), 512))
	s := &server{root: root, guestAgent: []byte("agent"), nativeWorkers: true}
	previousImage, hadImage := cloudImages["k2-seed"]
	t.Cleanup(func() {
		if hadImage {
			cloudImages["k2-seed"] = previousImage
		} else {
			delete(cloudImages, "k2-seed")
		}
	})
	cloudImages["k2-seed"] = cloudImage{URL: "http://127.0.0.1:1/k2", Filename: "k2-seed.raw"}
	if err := os.MkdirAll(filepath.Join(root, "cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cache", "k2-seed.raw"), bytes.Repeat([]byte("i"), 512), 0o600); err != nil {
		t.Fatal(err)
	}
	previousSeed := createMachineSeed
	previousAgent := machineBundledGuestAgent
	t.Cleanup(func() { createMachineSeed = previousSeed })
	t.Cleanup(func() { machineBundledGuestAgent = previousAgent })
	createMachineSeed = func(context.Context, string, string, string, []byte, bool, string) error {
		return errors.New("seed failed")
	}
	machineBundledGuestAgent = func() ([]byte, error) { return []byte("agent"), nil }
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "seed-fail", Distro: "k2-seed"}); status.Code(err) != codes.Internal {
		t.Fatalf("seed error=%v", err)
	}
	createMachineSeed = previousSeed
	if _, err := os.Stat(filepath.Join(root, "machines", "seed-fail")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed seed left machine: %v", err)
	}

	s.guestAgent = []byte("agent")
	if _, err := s.createManagedMachine(t.Context(), &api.CreateMachineRequest{Name: "mach-system", Image: image, Isolated: true}, true); err != nil {
		t.Fatalf("protected create=%v", err)
	}
	state, err := legacy.Load(root)
	if err != nil || len(state.Machines) != 1 || !state.Machines[0].IsSystem() || state.Config.DefaultMachine != "" {
		t.Fatalf("protected state=%+v err=%v", state, err)
	}
}

func TestK2CreateFailureEdges(t *testing.T) {
	root := t.TempDir()
	badImage := k2Raw(t, root, "bad.raw", []byte("not a raw disk"))
	s := &server{root: root}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "bad-image", Image: badImage}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad image=%v", err)
	}

	image := k2Raw(t, root, "prepared.raw", bytes.Repeat([]byte("i"), 512))
	previousCopy := createDiskCopy
	t.Cleanup(func() { createDiskCopy = previousCopy })
	ctx, cancel := context.WithCancel(t.Context())
	createDiskCopy = func(_, target string) error {
		if err := os.WriteFile(target, bytes.Repeat([]byte("d"), 512), 0o600); err != nil {
			return err
		}
		cancel()
		return nil
	}
	if _, err := s.CreateMachine(ctx, &api.CreateMachineRequest{Name: "copy-cancel", Image: image, DiskGib: 1}); status.Code(err) != codes.Canceled {
		t.Fatalf("copy cancellation=%v", err)
	}

	createDiskCopy = func(_, target string) error {
		if err := os.WriteFile(target, bytes.Repeat([]byte("d"), 512), 0o600); err != nil {
			return err
		}
		return os.Mkdir(filepath.Join(filepath.Dir(target), "machine.yaml"), 0o700)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "metadata-fail", Image: image, DiskGib: 1}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("metadata failure=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "machines", "metadata-fail")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metadata failure left directory: %v", err)
	}
}

func TestK2SparseCopyErrorsAndHoles(t *testing.T) {
	root := t.TempDir()
	sourcePath := filepath.Join(root, "sparse")
	source, err := os.OpenFile(sourcePath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Truncate(8 << 20); err != nil {
		source.Close()
		t.Fatal(err)
	}
	if _, err := source.WriteAt([]byte("start"), 0); err != nil {
		source.Close()
		t.Fatal(err)
	}
	if _, err := source.WriteAt([]byte("end"), 6<<20); err != nil {
		source.Close()
		t.Fatal(err)
	}
	destinationPath := filepath.Join(root, "destination")
	destination, err := os.OpenFile(destinationPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		source.Close()
		t.Fatal(err)
	}
	digest, err := sparseCopyOpenFile(t.Context(), source, destination)
	if err != nil {
		source.Close()
		destination.Close()
		t.Fatal(err)
	}
	source.Close()
	destination.Close()
	wantData, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(wantData)
	if digest != hex.EncodeToString(want[:]) {
		t.Fatalf("sparse digest=%q want=%x", digest, want)
	}
	gotData, err := os.ReadFile(destinationPath)
	if err != nil || !bytes.Equal(gotData, wantData) {
		t.Fatalf("sparse data equal=%v err=%v", bytes.Equal(gotData, wantData), err)
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	openSource, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	openDestination, err := os.OpenFile(filepath.Join(root, "canceled"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		openSource.Close()
		t.Fatal(err)
	}
	if _, err := sparseCopyOpenFile(canceled, openSource, openDestination); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled sparse copy=%v", err)
	}
	openSource.Close()
	openDestination.Close()

	closed, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	destination, err = os.OpenFile(filepath.Join(root, "closed-destination"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sparseCopyOpenFile(t.Context(), closed, destination); err == nil {
		t.Fatal("closed sparse source accepted")
	}
	destination.Close()
}

type k2ErrorWriter struct{}

func (k2ErrorWriter) Write([]byte) (int, error) { return 0, errors.New("hash failed") }

func TestK2CopyDataRangeBranches(t *testing.T) {
	root := t.TempDir()
	sourcePath := k2Raw(t, root, "source", []byte("abcdef"))
	source, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	destination, err := os.OpenFile(filepath.Join(root, "destination"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		source.Close()
		t.Fatal(err)
	}
	if err := copyDataRange(t.Context(), source, destination, 0, 6, io.Discard, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	if err := copyDataRange(t.Context(), source, destination, 0, 7, io.Discard, make([]byte, 4)); !errors.Is(err, io.EOF) {
		t.Fatalf("short source error=%v", err)
	}
	if err := copyDataRange(t.Context(), source, destination, 0, 1, k2ErrorWriter{}, make([]byte, 4)); err == nil {
		t.Fatal("hash writer failure lost")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := copyDataRange(canceled, source, destination, 0, 1, io.Discard, make([]byte, 4)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled data range=%v", err)
	}
	source.Close()
	destination.Close()
}

func TestK2SafeImportMachinesRoot(t *testing.T) {
	root := t.TempDir()
	got, err := safeImportMachinesRoot(root, "")
	if err != nil || got != filepath.Join(root, "machines") {
		t.Fatalf("create machines root=%q err=%v", got, err)
	}
	if got, err := safeImportMachinesRoot(root, filepath.Join(root, "machines")); err != nil || got == "" {
		t.Fatalf("existing machines root=%q err=%v", got, err)
	}
	for _, configured := range []string{"relative", filepath.Join(root, "other")} {
		if _, err := safeImportMachinesRoot(root, configured); err == nil {
			t.Fatalf("unsafe configured root %q accepted", configured)
		}
	}
	fileRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(fileRoot, "machines"), []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := safeImportMachinesRoot(fileRoot, ""); err == nil {
		t.Fatal("file machines root accepted")
	}
	linkBase := t.TempDir()
	actual := t.TempDir()
	if err := os.Symlink(actual, filepath.Join(linkBase, "machines")); err != nil {
		t.Fatal(err)
	}
	if _, err := safeImportMachinesRoot(linkBase, ""); err == nil {
		t.Fatal("symlink machines root accepted")
	}
	rootLinkParent := t.TempDir()
	rootTarget := t.TempDir()
	if err := os.Symlink(rootTarget, filepath.Join(rootLinkParent, "state")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(rootTarget, "machines"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := safeImportMachinesRoot(filepath.Join(rootLinkParent, "state"), ""); err == nil {
		t.Fatal("noncanonical root accepted")
	}
}

func TestK2ExportMachineErrors(t *testing.T) {
	cases := []struct {
		name string
		call func(*testing.T, *server) error
		code codes.Code
	}{
		{"canceled", func(t *testing.T, s *server) error {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := s.ExportMachine(ctx, &api.ExportMachineRequest{Name: "fixture", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.Canceled},
		{"missing-machine", func(t *testing.T, s *server) error {
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "missing", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.NotFound},
		{"bad-destination", func(t *testing.T, s *server) error {
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: "relative"})
			return err
		}, codes.InvalidArgument},
		{"existing-destination", func(t *testing.T, s *server) error {
			destination := filepath.Join(t.TempDir(), "disk")
			k2Raw(t, filepath.Dir(destination), filepath.Base(destination), []byte("exists"))
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: destination})
			return err
		}, codes.AlreadyExists},
		{"existing-metadata", func(t *testing.T, s *server) error {
			destination := filepath.Join(t.TempDir(), "disk")
			k2Raw(t, filepath.Dir(destination), filepath.Base(destination)+".mach-meta", []byte("exists"))
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: destination})
			return err
		}, codes.AlreadyExists},
		{"missing-disk", func(t *testing.T, s *server) error {
			if err := os.Remove(filepath.Join(s.root, "machines", "fixture", "disk.raw")); err != nil {
				t.Fatal(err)
			}
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.FailedPrecondition},
		{"running", func(t *testing.T, s *server) error {
			state, err := legacy.Load(s.root)
			if err != nil {
				t.Fatal(err)
			}
			s.workers.byID = map[string]*managedWorker{state.Machines[0].ID: {ready: true}}
			_, err = s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.FailedPrecondition},
		{"bad-state", func(t *testing.T, s *server) error {
			s.root = filepath.Join(s.root, "bad-root")
			if err := os.WriteFile(s.root, []byte("not a directory"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.FailedPrecondition},
		{"bad-parent", func(t *testing.T, s *server) error {
			destination := filepath.Join(t.TempDir(), "missing", "disk")
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: destination})
			return err
		}, codes.InvalidArgument},
		{"quiescent", func(t *testing.T, s *server) error {
			if err := os.MkdirAll(filepath.Join(s.root, "run"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(s.root, "run", "daemon.pid"), []byte("1"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.Aborted},
		{"copy-failure", func(t *testing.T, s *server) error {
			previous := cloneOpenFile
			t.Cleanup(func() { cloneOpenFile = previous })
			cloneOpenFile = func(*os.File, string) error { return errors.New("copy failed") }
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.Internal},
		{"source-changed", func(t *testing.T, s *server) error {
			previous := cloneOpenFile
			t.Cleanup(func() { cloneOpenFile = previous })
			cloneOpenFile = func(source *os.File, target string) error {
				if _, err := source.Seek(0, io.SeekStart); err != nil {
					return err
				}
				data, err := io.ReadAll(source)
				if err != nil {
					return err
				}
				if err := os.WriteFile(target, data, 0o600); err != nil {
					return err
				}
				return os.Truncate(filepath.Join(s.root, "machines", "fixture", "disk.raw"), 1024)
			}
			_, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: "fixture", Destination: filepath.Join(t.TempDir(), "disk")})
			return err
		}, codes.Aborted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := k2MachineServer(t)
			if got := status.Code(tc.call(t, s)); got != tc.code {
				t.Fatalf("code=%v want=%v", got, tc.code)
			}
		})
	}
}

func TestK2ImportMachineErrors(t *testing.T) {
	validMetadata := `{"schema":1,"distro":"debian","architecture":"aarch64","cpus":1,"memory_mib":64,"disk_gib":1}`
	for _, tc := range []struct {
		name     string
		metadata string
		request  func(string) *api.ImportMachineRequest
		code     codes.Code
	}{
		{"bad-name", validMetadata, func(source string) *api.ImportMachineRequest {
			return &api.ImportMachineRequest{Source: source, Name: "Bad_Name"}
		}, codes.InvalidArgument},
		{"protected-name", validMetadata, func(source string) *api.ImportMachineRequest {
			return &api.ImportMachineRequest{Source: source, Name: "mach-system"}
		}, codes.InvalidArgument},
		{"bad-arch", `{"schema":1,"distro":"debian","architecture":"x86_64"}`, func(source string) *api.ImportMachineRequest {
			return &api.ImportMachineRequest{Source: source, Name: "bad-arch"}
		}, codes.InvalidArgument},
		{"bad-distro", `{"schema":1,"distro":"Bad Distro","architecture":"aarch64"}`, func(source string) *api.ImportMachineRequest {
			return &api.ImportMachineRequest{Source: source, Name: "bad-distro"}
		}, codes.InvalidArgument},
		{"bad-meta", "{", func(source string) *api.ImportMachineRequest {
			return &api.ImportMachineRequest{Source: source, Name: "bad-meta"}
		}, codes.InvalidArgument},
		{"huge-memory", `{"schema":1,"distro":"debian","architecture":"aarch64","memory_mib":18446744073709551615}`, func(source string) *api.ImportMachineRequest {
			return &api.ImportMachineRequest{Source: source, Name: "huge-memory"}
		}, codes.InvalidArgument},
		{"relative-source", validMetadata, func(string) *api.ImportMachineRequest {
			return &api.ImportMachineRequest{Source: "relative", Name: "relative"}
		}, codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := k2ImportSource(t, tc.metadata)
			s := &server{root: t.TempDir(), guestAgent: []byte("agent")}
			if got := status.Code(func() error { _, err := s.ImportMachine(t.Context(), tc.request(source)); return err }()); got != tc.code {
				t.Fatalf("code=%v want=%v", got, tc.code)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (&server{root: t.TempDir()}).ImportMachine(ctx, &api.ImportMachineRequest{Source: k2ImportSource(t, validMetadata), Name: "canceled"}); status.Code(err) != codes.Canceled {
		t.Fatalf("canceled import=%v", err)
	}
	badState := &server{root: filepath.Join(t.TempDir(), "missing-root")}
	if err := os.WriteFile(badState.root, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := badState.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: k2ImportSource(t, validMetadata), Name: "bad-state"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("bad state import=%v", err)
	}
	quiescentRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(quiescentRoot, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quiescentRoot, "run", "daemon.pid"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&server{root: quiescentRoot}).ImportMachine(t.Context(), &api.ImportMachineRequest{Source: k2ImportSource(t, validMetadata), Name: "quiescent"}); status.Code(err) != codes.Aborted {
		t.Fatalf("quiescent import=%v", err)
	}

	previousSeed := createMachineImportSeed
	t.Cleanup(func() { createMachineImportSeed = previousSeed })
	createMachineImportSeed = func(context.Context, string, string, string, []byte, bool, string) error { return nil }
	source := k2ImportSource(t, validMetadata)
	s := &server{root: t.TempDir(), guestAgent: []byte("agent")}
	if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: source, Name: "restored"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: source, Name: "restored"}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("duplicate import=%v", err)
	}
	shareSource := k2ImportSource(t, validMetadata)
	shareRoot := t.TempDir()
	if _, err := (&server{root: shareRoot, guestAgent: []byte("agent")}).ImportMachine(t.Context(), &api.ImportMachineRequest{Source: shareSource, Name: "shared", ShareUsers: true}); err != nil {
		t.Fatalf("shared import=%v", err)
	}
	shareState, err := legacy.Load(shareRoot)
	if err != nil || len(shareState.Machines) != 1 || shareState.Machines[0].Config.Isolated {
		t.Fatalf("shared import state=%+v err=%v", shareState, err)
	}
	existingRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(existingRoot, "machines", "existing"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (&server{root: existingRoot, guestAgent: []byte("agent")}).ImportMachine(t.Context(), &api.ImportMachineRequest{Source: k2ImportSource(t, validMetadata), Name: "existing"}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("existing import=%v", err)
	}
	previousClone := cloneOpenFile
	t.Cleanup(func() { cloneOpenFile = previousClone })
	cloneOpenFile = func(*os.File, string) error { return errors.New("import copy failed") }
	copySource := k2ImportSource(t, validMetadata)
	if _, err := (&server{root: t.TempDir(), guestAgent: []byte("agent")}).ImportMachine(t.Context(), &api.ImportMachineRequest{Source: copySource, Name: "copy-failed"}); status.Code(err) != codes.Internal {
		t.Fatalf("import copy failure=%v", err)
	}
	cloneOpenFile = previousClone
	changedSource := k2ImportSource(t, validMetadata)
	changedRoot := t.TempDir()
	cloneOpenFile = func(sourceFile *os.File, target string) error {
		if _, err := sourceFile.Seek(0, io.SeekStart); err != nil {
			return err
		}
		data, err := io.ReadAll(sourceFile)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return err
		}
		return os.Truncate(changedSource, 1536)
	}
	if _, err := (&server{root: changedRoot, guestAgent: []byte("agent")}).ImportMachine(t.Context(), &api.ImportMachineRequest{Source: changedSource, Name: "source-changed"}); status.Code(err) != codes.Aborted {
		t.Fatalf("import changed source=%v", err)
	}
	cloneOpenFile = previousClone

	failing := errors.New("seed import failed")
	createMachineImportSeed = func(context.Context, string, string, string, []byte, bool, string) error { return failing }
	failedSource := k2ImportSource(t, validMetadata)
	failedRoot := t.TempDir()
	failedServer := &server{root: failedRoot, guestAgent: []byte("agent")}
	if _, err := failedServer.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: failedSource, Name: "failed"}); status.Code(err) != codes.Internal || !strings.Contains(err.Error(), failing.Error()) {
		t.Fatalf("seed failure=%v", err)
	}
	entries, err := os.ReadDir(filepath.Join(failedRoot, "machines"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed import staging entries=%v err=%v", entries, err)
	}
}

func TestK2ExecBookkeepingBranches(t *testing.T) {
	s, _ := p11NewState(t)
	previousConnect := connectGuestWorker
	connectGuestWorker = func(string) (*grpc.ClientConn, error) { return nil, errors.New("guest socket unavailable") }
	t.Cleanup(func() { connectGuestWorker = previousConnect })
	if _, _, err := s.machineGuestClientMode(t.Context(), "debian", false); status.Code(err) != codes.Unavailable {
		t.Fatalf("missing guest socket=%v", err)
	}
	if _, _, err := s.machineGuestClientMode(t.Context(), "missing", false); status.Code(err) != codes.NotFound {
		t.Fatalf("missing machine=%v", err)
	}
	if got := s.probeWorkerIP("missing"); got != "" {
		t.Fatalf("missing probe=%q", got)
	}
	worker := &managedWorker{}
	s.workers.byID = map[string]*managedWorker{"p11-id": worker}
	if got := s.probeWorkerIP("p11-id"); got != "" {
		t.Fatalf("socket probe=%q", got)
	}
	s.refreshWorkerIP(worker, "p11-id")
	s.dropGuestConn(t.Context(), "missing")
	s.dropGuestConn(t.Context(), "debian")
	if cached, ok := s.cacheGuestConn("missing", nil); ok || cached != nil {
		t.Fatalf("missing cache accepted: %v %v", cached, ok)
	}
	worker.stopping = true
	if cached, ok := s.cacheGuestConn("p11-id", nil); ok || cached != nil {
		t.Fatalf("stopping cache accepted: %v %v", cached, ok)
	}
	if _, _, err := s.execClient(t.Context(), &api.ExecStart{Machine: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("exec missing machine=%v", err)
	}
	if _, _, err := s.execClient(t.Context(), &api.ExecStart{EphemeralDistro: "debian", Arguments: []string{"true"}}); status.Code(err) != codes.Unavailable {
		t.Fatalf("ephemeral exec=%v", err)
	}
}

func TestK2EphemeralClientStopsBeforeWorker(t *testing.T) {
	root := k2ValidEphemeralRoot(t)
	if err := os.RemoveAll(filepath.Join(root, "run")); err != nil {
		t.Fatal(err)
	}
	ephemeralServer := &server{root: root, nativeWorkers: true, ephemeral: make(chan struct{}, 1)}
	if _, _, err := ephemeralServer.ephemeralClientOnce(t.Context(), "debian"); status.Code(err) != codes.Internal {
		t.Fatalf("missing machines root/run error=%v", err)
	}

	root = k2ValidEphemeralRoot(t)
	ephemeralServer = &server{root: root, nativeWorkers: true, ephemeral: make(chan struct{}, 1)}
	ephemeralServer.bootGate = newBootGate(1)
	ephemeralServer.bootGate.close()
	if _, _, err := ephemeralServer.ephemeralClient(t.Context(), "debian"); status.Code(err) != codes.Unavailable {
		t.Fatalf("closed boot gate error=%v", err)
	}

	root = k2ValidEphemeralRoot(t)
	ephemeralServer = &server{root: root, nativeWorkers: true, ephemeral: make(chan struct{}, 1)}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := ephemeralServer.ephemeralClientOnce(canceled, "debian"); status.Code(err) != codes.Unavailable {
		t.Fatalf("canceled ephemeral error=%v", err)
	}

	root = k2ValidEphemeralRoot(t)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("["), 0o600); err != nil {
		t.Fatal(err)
	}
	ephemeralServer = &server{root: root, nativeWorkers: true, ephemeral: make(chan struct{}, 1)}
	if _, _, err := ephemeralServer.ephemeralClientOnce(t.Context(), "debian"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("invalid state error=%v", err)
	}
}

func TestK2EphemeralClientRetriesStartupTimeout(t *testing.T) {
	previous := ephemeralClientOnceCall
	t.Cleanup(func() { ephemeralClientOnceCall = previous })
	calls := 0
	ephemeralClientOnceCall = func(*server, context.Context, string) (guest.GuestServiceClient, func() error, error) {
		calls++
		if calls == 1 {
			return nil, nil, errAgentStartupTimeout
		}
		return nil, func() error { return nil }, nil
	}
	s := &server{}
	client, finish, err := s.ephemeralClient(t.Context(), "debian")
	if err != nil || client != nil || finish == nil || calls != 2 {
		t.Fatalf("retry client=%v finish-present=%v err=%v calls=%d", client, finish != nil, err, calls)
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
}

func TestK2EphemeralTemplateAdmissionFailures(t *testing.T) {
	root := k2ValidEphemeralRoot(t)
	s := &server{root: root, nativeWorkers: true, ephemeral: make(chan struct{}, 1)}
	if _, _, err := s.ephemeralClientOnce(t.Context(), "unknown"); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown template=%v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "templates", "debian")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ephemeralClientOnce(t.Context(), "debian"); err == nil {
		t.Fatal("catalogued template unexpectedly started")
	}
	if len(s.ephemeral) != 0 {
		t.Fatal("failed ephemeral admission leaked its slot")
	}
}
