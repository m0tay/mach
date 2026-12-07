package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/legacy"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func p8WriteTemplate(t *testing.T, root, distro, body string) string {
	t.Helper()
	dir := filepath.Join(root, "templates", distro)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, "template.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestP8LoadEphemeralTemplateErrors(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name   string
		distro string
		setup  func()
		code   codes.Code
		text   string
	}{
		{"invalid", "Bad", nil, codes.InvalidArgument, "invalid distro"},
		{"missing", "missing", nil, codes.NotFound, "no prepared"},
		{"missing-file", "nofile", func() { p8WriteTemplate(t, root, "nofile", "") }, codes.FailedPrecondition, "no such file"},
		{"bad-json", "badjson", func() { p8WriteTemplate(t, root, "badjson", "{") }, codes.FailedPrecondition, "template must define"},
		{"bad-fields", "badfields", func() { p8WriteTemplate(t, root, "badfields", `{"machine_id":"x","cpus":0,"memory_mib":1}`) }, codes.FailedPrecondition, "template must define"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setup != nil {
				tc.setup()
			}
			_, _, err := loadEphemeralTemplate(root, tc.distro)
			if status.Code(err) != tc.code || !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("error = %v, want %s containing %q", err, tc.code, tc.text)
			}
		})
	}
	fileRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(fileRoot, "templates"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadEphemeralTemplate(fileRoot, "alpine"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("broken template root code = %v", status.Code(err))
	}
	symlinkRoot := t.TempDir()
	dir := p8WriteTemplate(t, symlinkRoot, "link", `{"machine_id":"x","cpus":1,"memory_mib":1}`)
	_ = dir
	if err := os.RemoveAll(filepath.Join(symlinkRoot, "templates", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), filepath.Join(symlinkRoot, "templates", "link")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadEphemeralTemplate(symlinkRoot, "link"); status.Code(err) != codes.NotFound {
		t.Fatalf("dangling symlink code = %v", status.Code(err))
	}
}

func TestP8RecoverEphemeralScratchBranches(t *testing.T) {
	if err := recoverEphemeralScratch(filepath.Join(t.TempDir(), "absent")); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "run"), []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverEphemeralScratch(root); err == nil {
		t.Fatal("run file unexpectedly recovered")
	}
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "run", "ephemeral-bad"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "run", "ephemeral-bad", ephemeralLeaseName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := recoverEphemeralScratch(root); err == nil {
		t.Fatal("invalid lease unexpectedly recovered")
	}
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "run", "ephemeral-socket"), 0o700); err != nil {
		t.Fatal(err)
	}
	lease, err := openEphemeralLease(filepath.Join(root, "run", "ephemeral-socket"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	path := GuestSocketPath(root, "ephemeral-socket")
	if err := os.WriteFile(path, []byte("regular"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverEphemeralScratch(root); err == nil || !strings.Contains(err.Error(), "recover ephemeral scratch") {
		t.Fatalf("regular socket path error = %v", err)
	}
}

func TestP8ConfiguredBootConcurrency(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  uint32
		env  string
		want int
	}{
		{"default", 0, "", defaultBootConcurrency},
		{"config", 7, "", 7},
		{"bad-config", 99, "", defaultBootConcurrency},
		{"env", 2, "5", 5},
		{"bad-env", 2, "nope", 2},
		{"env-low", 2, "0", 2},
		{"env-high", 2, "17", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MACH_BOOT_CONCURRENCY", tc.env)
			if got := configuredBootConcurrency(legacy.Config{BootConcurrency: tc.cfg}); got != tc.want {
				t.Fatalf("limit = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestP8BootGateClosedGrantedAndLimit(t *testing.T) {
	gate := newBootGate(0)
	if gate.limit != defaultBootConcurrency {
		t.Fatalf("invalid limit = %d", gate.limit)
	}
	gate.close()
	gate.close()
	if _, _, err := gate.acquire(context.Background(), nil); !errors.Is(err, errBootGateClosed) {
		t.Fatalf("closed acquire = %v", err)
	}
	gate = newBootGate(1)
	hold, _, err := gate.acquire(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queued := make(chan int, 1)
	result := make(chan error, 1)
	go func() {
		_, _, err := gate.acquire(ctx, func(position int) { queued <- position })
		result <- err
	}()
	if got := <-queued; got != 1 {
		t.Fatalf("queue position = %d", got)
	}
	gate.setLimit(0)
	hold()
	select {
	case <-result:
		t.Fatal("waiter completed before cancellation")
	default:
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v", err)
	}
	gate.setLimit(1)
	release, _, err := gate.acquire(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestP8BootGateForAndReleaseOnce(t *testing.T) {
	s := &server{}
	t.Setenv("MACH_BOOT_CONCURRENCY", "4")
	gate := s.bootGateFor(legacy.Config{})
	if gate != s.bootGate || gate.limit != 4 {
		t.Fatalf("boot gate was not initialized from config: %+v", gate)
	}
	release, _, err := gate.acquire(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	if gate.active != 0 {
		t.Fatalf("active after repeated release = %d", gate.active)
	}
}

func TestP8EphemeralAdmissionErrors(t *testing.T) {
	s := &server{root: t.TempDir(), ephemeral: make(chan struct{}, 1)}
	if _, _, err := s.ephemeralClientOnce(context.Background(), "debian"); status.Code(err) != codes.Unavailable {
		t.Fatalf("non-native error = %v", err)
	}
	s.nativeWorkers = true
	s.ephemeral <- struct{}{}
	if _, _, err := s.ephemeralClientOnce(context.Background(), "debian"); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("full-worker error = %v", err)
	}
	<-s.ephemeral
	s.workers.closing = true
	if _, _, err := s.ephemeralClientOnce(context.Background(), "debian"); status.Code(err) != codes.Unavailable {
		t.Fatalf("closing error = %v", err)
	}
	s.workers.closing = false
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.ephemeralClientOnce(ctx, "debian"); status.Code(err) != codes.Unavailable {
		t.Fatalf("canceled error = %v", err)
	}
}

func TestP8SocketPathsAndDirectoryValidation(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	if SocketPath(root) != filepath.Join(root, "run", "machd.sock") || FDSocketPath(root) != filepath.Join(root, "run", "machd-fd.sock") {
		t.Fatal("socket path mismatch")
	}
	if !strings.HasPrefix(filepath.Base(GuestSocketPath(root, "id")), "guest-") {
		t.Fatal("guest socket hash missing")
	}
	parent := filepath.Join(t.TempDir(), "parent")
	if err := os.WriteFile(parent, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenLocal(filepath.Join(parent, "sock")); err == nil {
		t.Fatal("listener created below regular file")
	}
	unsafe := filepath.Join(t.TempDir(), "unsafe")
	if err := os.Mkdir(unsafe, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unsafe); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(unsafe, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := prepareSocketDirectory(filepath.Join(unsafe, "sock")); err == nil {
		t.Fatal("world-writable directory accepted")
	}
}

func TestP8PeerAllowedMatrix(t *testing.T) {
	local := uint32(os.Geteuid())
	for _, tc := range []struct {
		uid, peer  uint32
		controller bool
		want       bool
	}{
		{local, local, false, true},
		{local + 1, local, false, false},
		{0, local, false, false},
		{0, local, true, runtime.GOOS == "darwin"},
	} {
		if got := peerAllowed(tc.uid, tc.peer, tc.controller); got != tc.want {
			t.Errorf("peerAllowed(%d,%d,%v) = %v, want %v", tc.uid, tc.peer, tc.controller, got, tc.want)
		}
	}
}
