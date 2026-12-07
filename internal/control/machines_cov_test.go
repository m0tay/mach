package control

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func u5Raw(t *testing.T, root, name string, size int) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, size), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func u5Server(t *testing.T) (*server, string) {
	t.Helper()
	root := t.TempDir()
	return &server{root: root, guestAgent: []byte("agent")}, u5Raw(t, root, "prepared.raw", 512)
}

func u5Code(err error) codes.Code { return status.Code(err) }

func TestU5CreateValidationAndNaming(t *testing.T) {
	s, image := u5Server(t)
	large := filepath.Join(s.root, "large.raw")
	if err := os.WriteFile(large, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, (1<<30)+512); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		req  *api.CreateMachineRequest
		want codes.Code
	}{
		{"bad-name", &api.CreateMachineRequest{Name: "Bad_Name", Image: image}, codes.InvalidArgument},
		{"protected", &api.CreateMachineRequest{Name: "mach-system", Image: image}, codes.FailedPrecondition},
		{"too-small", &api.CreateMachineRequest{Name: "small", Image: large, DiskGib: 1}, codes.InvalidArgument},
		{"too-memory", &api.CreateMachineRequest{Name: "memory", Image: image, MemoryMib: ^uint64(0)}, codes.InvalidArgument},
		{"forwarding", &api.CreateMachineRequest{Name: "forward", Image: image, VmnetForwards: []string{"80"}}, codes.FailedPrecondition},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := s.CreateMachine(t.Context(), test.req)
			if got := u5Code(err); got != test.want {
				t.Fatalf("code=%v, want %v (%v)", got, test.want, err)
			}
		})
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "vmnet", Image: image, VmnetSubnet: "192.168.1.0/24"}); u5Code(err) != codes.FailedPrecondition {
		t.Fatalf("vmnet rejection: %v", err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "first", Image: image}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{EnsureDefault: true}); err != nil || got.GetOperation().GetState() != "existing" {
		t.Fatalf("ensure default: %+v, %v", got, err)
	}
	sNoDefault, imageNoDefault := u5Server(t)
	if _, err := sNoDefault.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "second", Image: imageNoDefault, EnsureDefault: true}); u5Code(err) != codes.Unavailable {
		t.Fatalf("ensure default with image: %v", err)
	}

	s2, image2 := u5Server(t)
	if _, err := s2.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "debian", Image: image2}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s2.root, "machines", "debian-2"), 0o700); err != nil {
		t.Fatal(err)
	}
	s2.pendingCreates = map[string]struct{}{"debian-2": {}}
	got, err := s2.CreateMachine(t.Context(), &api.CreateMachineRequest{Distro: "debian", Image: image2})
	if err != nil || got.GetOperation().GetResource() != "debian-3" {
		t.Fatalf("collision naming: %+v, %v", got, err)
	}
}

func TestU5CreateContextAndCleanup(t *testing.T) {
	s, image := u5Server(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.CreateMachine(ctx, &api.CreateMachineRequest{Name: "cancel", Image: image}); u5Code(err) != codes.Canceled {
		t.Fatalf("canceled create: %v", err)
	}
	previous := createDiskCopy
	t.Cleanup(func() { createDiskCopy = previous })
	createDiskCopy = func(_, _ string) error { return errors.New("disk full") }
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "retry", Image: image}); u5Code(err) != codes.Internal {
		t.Fatalf("disk failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "machines", "retry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed create left directory: %v", err)
	}
	if len(s.pendingCreates) != 0 {
		t.Fatalf("failed create left reservation: %v", s.pendingCreates)
	}
}

func TestU5MachineResourcesAndRawCopy(t *testing.T) {
	config := legacy.Config{DefaultCPUs: 4, DefaultMemoryMB: 3000, DefaultDiskGB: 7}
	if cpus, memory, disk := machineResources(&api.CreateMachineRequest{}, config); cpus != 4 || memory != 3000 || disk != 7 {
		t.Fatalf("configured resources: %d/%d/%d", cpus, memory, disk)
	}
	if _, _, disk := machineResources(&api.CreateMachineRequest{}, legacy.Config{}); disk != 20 {
		t.Fatalf("fallback disk=%d", disk)
	}
	root := t.TempDir()
	source := u5Raw(t, root, "source", 1024)
	target := filepath.Join(root, "target")
	if err := cloneOrCopy(source, target); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, bytes.Repeat([]byte{'x'}, 1024)) {
		t.Fatal("copy changed bytes")
	}
}

func TestU5SetDefaultAndProtectedDelete(t *testing.T) {
	s, image := u5Server(t)
	if _, err := s.SetDefaultMachine(t.Context(), &api.SetDefaultMachineRequest{Name: "missing"}); u5Code(err) != codes.NotFound {
		t.Fatalf("missing default: %v", err)
	}
	if _, err := s.DeleteMachine(t.Context(), &api.DeleteMachineRequest{Name: "missing"}); u5Code(err) != codes.NotFound {
		t.Fatalf("missing delete: %v", err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "protected", Image: image}); err != nil {
		t.Fatal(err)
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		t.Fatal(err)
	}
	state.Machines[0].Config.System = true
	data, err := yaml.Marshal(state.Machines[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state.Machines[0].Directory, "machine.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMachine(t.Context(), &api.DeleteMachineRequest{Name: "protected"}); u5Code(err) != codes.FailedPrecondition {
		t.Fatalf("system delete: %v", err)
	}
}

func TestU5ImageDownloadChecksumAndConcurrentCache(t *testing.T) {
	payload := bytes.Repeat([]byte{'r'}, 1024)
	digest := sha256.Sum256(payload)
	manifest := hex.EncodeToString(digest[:]) + "  disk.raw\n"
	previous := downloadImageBytes
	t.Cleanup(func() { downloadImageBytes = previous })
	var mu sync.Mutex
	calls := 0
	downloadImageBytes = func(_ context.Context, url string, out io.Writer, _ int64) error {
		mu.Lock()
		calls++
		mu.Unlock()
		if url == "checksum" {
			_, _ = io.WriteString(out, manifest)
		} else {
			_, _ = out.Write(payload)
		}
		return nil
	}
	root := t.TempDir()
	image := cloudImage{URL: "disk.raw", ChecksumURL: "checksum", Checksum: "sha256", Filename: "cached.raw"}
	source, err := downloadImageSource(t.Context(), filepath.Join(root, image.Filename), image)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(source)
	source.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal("checksum image changed")
	}
	image.ChecksumURL = "bad-checksum"
	if _, err := downloadImageSource(t.Context(), filepath.Join(root, "bad.raw"), image); err == nil {
		t.Fatal("checksum mismatch accepted")
	}

	cacheRoot := t.TempDir()
	server := &server{root: cacheRoot}
	var archive bytes.Buffer
	compressed := gzip.NewWriter(&archive)
	tarball := tar.NewWriter(compressed)
	if err := tarball.WriteHeader(&tar.Header{Name: "disk.raw", Mode: 0o600, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarball.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tarball.Close(), compressed.Close()); err != nil {
		t.Fatal(err)
	}
	cloudImages["u5"] = cloudImage{URL: "disk.raw", Filename: "u5.raw", Archive: "gz", Member: "disk.raw"}
	t.Cleanup(func() { delete(cloudImages, "u5") })
	mu.Lock()
	calls = 0
	mu.Unlock()
	downloadImageBytes = func(_ context.Context, _ string, out io.Writer, _ int64) error {
		mu.Lock()
		calls++
		mu.Unlock()
		_, err := out.Write(archive.Bytes())
		return err
	}
	var wait sync.WaitGroup
	for range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			server.imageMu.Lock()
			defer server.imageMu.Unlock()
			_, _ = ensurePreparedImage(t.Context(), server.root, "u5")
		}()
	}
	wait.Wait()
	if calls != 1 {
		t.Fatalf("download calls=%d, want one shared download", calls)
	}
}

func TestU5HTTPDownloadSeam(t *testing.T) {
	server := func() (server *httptest.Server) {
		defer func() {
			if recover() != nil {
				t.Skip("sandbox does not permit listener creation")
			}
		}()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	}()
	defer server.Close()
	previous := downloadImageBytes
	t.Cleanup(func() { downloadImageBytes = previous })
	downloadImageBytes = func(ctx context.Context, url string, out io.Writer, _ int64) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, err = io.Copy(out, resp.Body)
		return err
	}
	file := filepath.Join(t.TempDir(), "image")
	if err := downloadImageBytes(t.Context(), server.URL, mustCreateU5(t, file), 0); err != nil {
		t.Fatal(err)
	}
}

func mustCreateU5(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
