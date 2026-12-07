package control

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestP9ImportHelpers(t *testing.T) {
	root := t.TempDir()
	if _, _, _, err := readDockerImportDescriptor(root); err == nil {
		t.Fatal("missing descriptor accepted")
	}
	for _, tc := range []struct {
		name string
		file string
		data string
		want string
	}{
		{"bad-yaml", "machine.yaml", "[", "parse"},
		{"incomplete", "machine.yaml", "id: x\n", "incomplete"},
		{"bad-json", "machine.json", "{", "parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, _, err := readDockerImportDescriptor(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v", err)
			}
		})
	}
	if err := os.WriteFile(filepath.Join(root, "machine.yaml"), []byte("id: id\nconfig:\n  name: x\nstate:\n  state: stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, name, _, err := readDockerImportDescriptor(root); err != nil || name != "machine.yaml" {
		t.Fatalf("yaml descriptor: %q %v", name, err)
	}
	if err := os.Remove(filepath.Join(root, "machine.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "machine.json"), []byte(`{"id":"id","config":{"name":"x"},"state":{"state":"stopped"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, name, _, err := readDockerImportDescriptor(root); err != nil || name != "machine.json" {
		t.Fatalf("json descriptor: %q %v", name, err)
	}

	for _, path := range []string{root, filepath.Join(root, "missing"), filepath.Join(root, "file")} {
		if path == filepath.Join(root, "file") {
			if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := openDockerImportSource(path); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	for _, name := range []string{"disk.raw", "efi_vars.bin"} {
		dir := t.TempDir()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openatRegular(-1, name); err == nil {
			t.Fatal("invalid fd accepted")
		}
	}
}

func TestP9CopyDigestAndPaths(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := copyOpenFile(ctx, f, filepath.Join(t.TempDir(), "out")); !errors.Is(err, context.Canceled) {
		t.Fatalf("copy cancel: %v", err)
	}
	if _, err := digestFile(ctx, source); !errors.Is(err, context.Canceled) {
		t.Fatalf("digest cancel: %v", err)
	}
	if _, err := digestOpenFile(ctx, f); !errors.Is(err, context.Canceled) {
		t.Fatalf("open digest cancel: %v", err)
	}
	if _, err := copyOpenFile(context.Background(), f, source); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing target: %v", err)
	}

	old := cloneOpenFile
	cloneOpenFile = func(*os.File, string) error { return syscall.EXDEV }
	t.Cleanup(func() { cloneOpenFile = old })
	got := filepath.Join(t.TempDir(), "clone")
	digest, err := copyOpenFile(context.Background(), f, got)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("hello"))
	if digest != fmt.Sprintf("%x", want) {
		t.Fatalf("digest %q", digest)
	}
	data, _ := os.ReadFile(got)
	if string(data) != "hello" {
		t.Fatalf("copy %q", data)
	}
	if !pathsOverlap("/a", "/a/b") || pathsOverlap("/a", "/ab") {
		t.Fatal("overlap calculation")
	}
	if _, err := safeImportMachinesRoot(t.TempDir(), "/tmp/elsewhere"); err == nil {
		t.Fatal("unsafe machines root")
	}
	if _, err := safeImportMachinesRoot(t.TempDir(), "relative"); err == nil {
		t.Fatal("relative machines root")
	}
	if err := validateImportRegularFile(filepath.Join(t.TempDir(), "missing"), true); err == nil {
		t.Fatal("missing file accepted")
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateImportRegularFile(empty, true); err == nil {
		t.Fatal("empty file accepted")
	}
	if sameFileIdentity(importFileIdentity{}, importFileIdentity{}) {
		t.Fatal("zero identities equal")
	}
	if got := digestBytes([]byte("x")); got == "" {
		t.Fatal("empty digest")
	}
}

func TestP9ImportStoppedAndStatus(t *testing.T) {
	dir := t.TempDir()
	file, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	source := &dockerImportSource{directory: file}
	for _, state := range []string{"running", "stopped"} {
		err := ensureDockerImportStopped(source, legacy.Machine{State: legacy.RecordedState{Name: state}, PID: 0})
		if state == "running" && err == nil {
			t.Fatal("running source accepted")
		}
		if state == "stopped" && err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureDockerImportStopped(source, legacy.Machine{State: legacy.RecordedState{Name: "stopped"}}); err == nil {
		t.Fatal("bad pid accepted")
	}
	file.Close()
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{{context.Canceled, codes.Canceled}, {context.DeadlineExceeded, codes.DeadlineExceeded}, {errors.New("x"), codes.Internal}} {
		if got := status.Code(dockerImportError(codes.Internal, tc.err)); got != tc.code {
			t.Errorf("code=%s want=%s", got, tc.code)
		}
	}
}

func TestP9MigrationValidation(t *testing.T) {
	root := t.TempDir()
	for _, reason := range []string{"", "bad\x00reason"} {
		if err := blockMigrationRollback(root, reason); err == nil {
			t.Fatal("bad rollback reason accepted")
		}
	}
	if err := blockMigrationRollback(root, "reason"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "migration-rollback-blocked")); string(data) != "reason\n" {
		t.Fatalf("block marker %q", data)
	}
	for _, data := range [][]byte{[]byte("["), []byte("a: 1\n---\nb: 2\n"), []byte("- item\n")} {
		if _, err := decodeConfig(data); err == nil {
			t.Fatalf("accepted config %q", data)
		}
	}
	doc, err := decodeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	setConfigValue(doc.Content[0], "x", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "y"})
	setConfigValue(doc.Content[0], "x", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "z"})
	if configValue(doc.Content[0], "x").Value != "z" || configValue(doc.Content[0], "missing") != nil {
		t.Fatal("config value helpers")
	}
	if _, err := migrateMetadata(root, false); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"schema_version: 3\n", "schema_version: nope\n"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := migrateMetadata(dir, false); !errors.Is(err, errMigrationConflict) {
			t.Fatalf("schema error=%v", err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"schema_version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := migrateMetadata(dir, false); !errors.Is(err, errMigrationConflict) {
		t.Fatalf("schema2 JSON=%v", err)
	}
	for _, pointer := range []*yaml.Node{nil, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "x"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "../bad"}} {
		if _, err := rollbackConfig(t.TempDir(), "", nil, pointer); !errors.Is(err, errMigrationConflict) {
			t.Fatalf("rollback pointer=%v", err)
		}
	}
}

func TestP9LegacyEngineHelpers(t *testing.T) {
	for _, tc := range []struct {
		name, engine string
		want         bool
	}{
		{"mach-system", "docker", true}, {"mach-docker", "docker", true}, {"mach-docker", "k3s", false}, {"mach-k8s", "k3s", true}, {"mach-kubernetes", "k3s", true},
	} {
		if got := hasLegacyMachine([]legacy.Machine{{Config: legacy.MachineConfig{Name: tc.name}}}, tc.engine); got != tc.want {
			t.Errorf("%s/%s=%v", tc.name, tc.engine, got)
		}
	}
	if dockerResponds(context.Background(), filepath.Join(t.TempDir(), "missing.sock")) {
		t.Fatal("missing socket responded")
	}
	if dockerResponds(context.Background(), "tcp://127.0.0.1:1") {
		t.Fatal("tcp URL treated as docker socket")
	}
	if _, err := dockerSocketPath(t.TempDir(), "~/"); err != nil {
		t.Fatal(err)
	}
	if _, err := dockerSocketPath(t.TempDir(), "~/.mach/../../escape"); err == nil {
		t.Fatal("escaped socket accepted")
	}
	root := t.TempDir()
	machineDir := filepath.Join(root, "machines", "mach-system")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("k8s:\n  port: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDir, "machine.yaml"), []byte("id: id\nconfig:\n  name: mach-system\nstate:\n  state: stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := &server{root: root}
	engine, err := server.legacyEngine(context.Background(), "docker")
	if err != nil || engine.State != "unavailable" || engine.Diagnostic == "" {
		t.Fatalf("legacy docker=%+v err=%v", engine, err)
	}
	if err := os.Remove(filepath.Join(machineDir, "machine.yaml")); err != nil {
		t.Fatal(err)
	}
	machineDir = filepath.Join(root, "machines", "mach-k8s")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDir, "machine.yaml"), []byte("id: id2\nconfig:\n  name: mach-k8s\nstate:\n  state: stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, err = server.legacyEngine(context.Background(), "k3s")
	if err != nil || engine.State != "unavailable" {
		t.Fatalf("legacy k3s=%+v err=%v", engine, err)
	}
}
