package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func l1ManagedSource(t *testing.T) (*server, legacy.Machine) {
	t.Helper()
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	payload := make([]byte, 512)
	copy(payload, "source disk")
	if err := os.WriteFile(image, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("test-agent")}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "source", Distro: "debian", Image: image, Isolated: true}); err != nil {
		t.Fatal(err)
	}
	state, err := legacy.Load(root)
	if err != nil || len(state.Machines) != 1 {
		t.Fatalf("source state: %+v, %v", state, err)
	}
	source := state.Machines[0]
	if err := os.WriteFile(filepath.Join(source.Directory, managedDiskMarker), []byte(source.ID), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source.Directory, cloneCapabilityFile), []byte(cloneCapability), 0o600); err != nil {
		t.Fatal(err)
	}
	return s, source
}

func l1AssertMetadataPrompt(t *testing.T, s *server, name string) {
	t.Helper()
	listDone := make(chan error, 1)
	go func() {
		_, err := s.ListMachines(context.Background(), &api.ListMachinesRequest{})
		listDone <- err
	}()
	l1AssertPrompt(t, "ListMachines", listDone)

	getDone := make(chan error, 1)
	go func() {
		_, err := s.GetMachine(context.Background(), &api.GetMachineRequest{Name: name})
		getDone <- err
	}()
	l1AssertPrompt(t, "GetMachine", getDone)
}

func l1AssertPrompt(t *testing.T, operation string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil && status.Code(err) != codes.NotFound {
			t.Fatalf("%s returned %v", operation, err)
		}
	case <-time.After(750 * time.Millisecond):
		t.Fatalf("%s blocked behind a disk operation", operation)
	}
}

func l1StagingDirs(t *testing.T, root, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "machines"))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			found = append(found, entry.Name())
		}
	}
	return found
}

func TestL1ExportUnlocksMetadataAndHoldsSourceLease(t *testing.T) {
	s, source := l1ManagedSource(t)
	destination := filepath.Join(t.TempDir(), "source.raw")
	entered, release := make(chan struct{}), make(chan struct{})
	previous := exportCopyDisk
	t.Cleanup(func() { exportCopyDisk = previous })
	exportCopyDisk = func(ctx context.Context, file *os.File, target string) (string, error) {
		close(entered)
		<-release
		return copyOpenFile(ctx, file, target)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.ExportMachine(context.Background(), &api.ExportMachineRequest{Name: source.Config.Name, Destination: destination})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(750 * time.Millisecond):
		t.Fatal("export did not reach disk copy")
	}
	l1AssertMetadataPrompt(t, s, source.Config.Name)
	deleteDone := make(chan error, 1)
	go func() {
		_, err := s.DeleteMachine(context.Background(), &api.DeleteMachineRequest{Name: source.Config.Name})
		deleteDone <- err
	}()
	select {
	case err := <-deleteDone:
		if status.Code(err) != codes.Aborted {
			t.Fatalf("delete during export = %v, want Aborted", err)
		}
	case <-time.After(750 * time.Millisecond):
		t.Fatal("delete did not resolve while export held the source lease")
	}
	if _, err := s.GetMachine(context.Background(), &api.GetMachineRequest{Name: source.Config.Name}); err != nil {
		t.Fatalf("source after blocked delete: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(destination); err != nil {
		t.Fatalf("export destination: %v", err)
	}
}

func TestL1ExportFailureCleansTemporaryFile(t *testing.T) {
	s, source := l1ManagedSource(t)
	destinationDir := t.TempDir()
	destination := filepath.Join(destinationDir, "source.raw")
	previous := exportCopyDisk
	t.Cleanup(func() { exportCopyDisk = previous })
	exportCopyDisk = func(context.Context, *os.File, string) (string, error) { return "", errors.New("copy failed") }
	if _, err := s.ExportMachine(context.Background(), &api.ExportMachineRequest{Name: source.Config.Name, Destination: destination}); status.Code(err) != codes.Internal {
		t.Fatalf("failed export = %v, want Internal", err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed export destination = %v", err)
	}
	if entries, err := os.ReadDir(destinationDir); err != nil || len(entries) != 0 {
		t.Fatalf("failed export temporary files: %v, %v", entries, err)
	}
}

func TestL1ImportUnlocksMetadataReservesNameAndCleansFailure(t *testing.T) {
	root := t.TempDir()
	sourceDir := t.TempDir()
	source := filepath.Join(sourceDir, "disk.raw")
	payload := make([]byte, 512)
	copy(payload, "import disk")
	if err := os.WriteFile(source, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source+".mach-meta", []byte(`{"schema":1,"distro":"debian","architecture":"aarch64","disk_gib":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, guestAgent: []byte("test-agent")}
	previousCopy, previousSeed := importCopyDisk, createMachineImportSeed
	t.Cleanup(func() { importCopyDisk, createMachineImportSeed = previousCopy, previousSeed })
	createMachineImportSeed = func(_ context.Context, directory, id, _ string, _ []byte, _ []HostShare, _ string) error {
		return os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	importCopyDisk = func(ctx context.Context, file *os.File, target string) (string, error) {
		close(entered)
		<-release
		return copyOpenFile(ctx, file, target)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.ImportMachine(context.Background(), &api.ImportMachineRequest{Source: source, Name: "restored"})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(750 * time.Millisecond):
		t.Fatal("import did not reach disk copy")
	}
	l1AssertMetadataPrompt(t, s, "restored")
	if _, err := s.ImportMachine(context.Background(), &api.ImportMachineRequest{Source: source, Name: "restored"}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("second import = %v, want AlreadyExists", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMachine(context.Background(), &api.GetMachineRequest{Name: "restored"}); err != nil {
		t.Fatalf("imported machine: %v", err)
	}
	if got := l1StagingDirs(t, root, ".vm-import-"); len(got) != 0 {
		t.Fatalf("import staging after success: %v", got)
	}

	importCopyDisk = func(context.Context, *os.File, string) (string, error) { return "", errors.New("copy failed") }
	if _, err := s.ImportMachine(context.Background(), &api.ImportMachineRequest{Source: source, Name: "failed"}); status.Code(err) != codes.Internal {
		t.Fatalf("failed import = %v, want Internal", err)
	}
	if len(s.pendingCreates) != 0 {
		t.Fatalf("failed import reservation: %v", s.pendingCreates)
	}
	if got := l1StagingDirs(t, root, ".vm-import-"); len(got) != 0 {
		t.Fatalf("import staging after failure: %v", got)
	}
}

func TestL1CloneUnlocksMetadataReservesNameAndHoldsSourceLease(t *testing.T) {
	s, source := l1ManagedSource(t)
	previousCopy, previousSeed := cloneMachineDisk, createMachineSeed
	t.Cleanup(func() { cloneMachineDisk, createMachineSeed = previousCopy, previousSeed })
	createMachineSeed = func(_ context.Context, directory, id, _ string, _ []byte, _ []HostShare, _ string) error {
		return os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	cloneMachineDisk = func(sourcePath, target string) error {
		close(entered)
		<-release
		return cloneOrCopy(sourcePath, target)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.CloneMachine(context.Background(), &api.CloneMachineRequest{Source: source.Config.Name, Name: "copy"})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(750 * time.Millisecond):
		t.Fatal("clone did not reach disk copy")
	}
	l1AssertMetadataPrompt(t, s, source.Config.Name)
	if _, err := s.CloneMachine(context.Background(), &api.CloneMachineRequest{Source: source.Config.Name, Name: "copy"}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("second clone = %v, want AlreadyExists", err)
	}
	deleteDone := make(chan error, 1)
	go func() {
		_, err := s.DeleteMachine(context.Background(), &api.DeleteMachineRequest{Name: source.Config.Name})
		deleteDone <- err
	}()
	select {
	case err := <-deleteDone:
		if status.Code(err) != codes.Aborted {
			t.Fatalf("delete during clone = %v, want Aborted", err)
		}
	case <-time.After(750 * time.Millisecond):
		t.Fatal("delete did not resolve while clone held the source lease")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMachine(context.Background(), &api.GetMachineRequest{Name: "copy"}); err != nil {
		t.Fatalf("cloned machine: %v", err)
	}
	if _, err := s.GetMachine(context.Background(), &api.GetMachineRequest{Name: source.Config.Name}); err != nil {
		t.Fatalf("source after blocked delete: %v", err)
	}

	cloneMachineDisk = func(string, string) error { return errors.New("copy failed") }
	if _, err := s.CloneMachine(context.Background(), &api.CloneMachineRequest{Source: source.Config.Name, Name: "failed"}); status.Code(err) != codes.Internal {
		t.Fatalf("failed clone = %v, want Internal", err)
	}
	if len(s.pendingCreates) != 0 {
		t.Fatalf("failed clone reservation: %v", s.pendingCreates)
	}
	if got := l1StagingDirs(t, s.root, ".clone-"); len(got) != 0 {
		t.Fatalf("clone staging after failure: %v", got)
	}
}
