package control

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/m0tay/mach/internal/legacy"
)

func TestLegacyEngineDiscoveryAndDockerPing(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "mach-docker-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	s := &server{root: root}
	report, err := s.legacyEngine(t.Context(), "docker")
	if err != nil || report.GetState() != "not configured" {
		t.Fatalf("fresh state: %v, %v", report, err)
	}
	if _, err := os.Stat(filepath.Join(root, "machines")); !os.IsNotExist(err) {
		t.Fatalf("discovery created state: %v", err)
	}
	path := filepath.Join(root, "docker.sock")
	listener, err := listenLocal(path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/_ping" {
			t.Errorf("unexpected Docker probe %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		io.WriteString(w, "OK")
	})}
	go server.Serve(listener)
	defer server.Close()
	if !dockerResponds(t.Context(), path) {
		t.Fatal("Docker fixture did not respond")
	}
	if hasLegacyMachine([]legacy.Machine{{Config: legacy.MachineConfig{Name: "mach-docker"}}}, "k3s") {
		t.Fatal("Docker-only legacy machine made K3s visible")
	}
}

func TestDockerSocketPathKeepsLegacyDefaultsInControllerRoot(t *testing.T) {
	root := t.TempDir()
	for _, configured := range []string{"", "~/.mach/run/docker.sock"} {
		path, err := dockerSocketPath(root, configured)
		if err != nil || path != filepath.Join(root, "run", "docker.sock") {
			t.Errorf("configured %q resolved to %q, %v", configured, path, err)
		}
	}
	absolute := filepath.Join(t.TempDir(), "custom.sock")
	if path, err := dockerSocketPath(root, absolute); err != nil || path != absolute {
		t.Fatalf("absolute socket resolved to %q, %v", path, err)
	}
	for _, configured := range []string{"docker.sock", "~/.mach/../installed.sock"} {
		if path, err := dockerSocketPath(root, configured); err == nil {
			t.Errorf("unsafe socket %q resolved to %q", configured, path)
		}
	}
}
