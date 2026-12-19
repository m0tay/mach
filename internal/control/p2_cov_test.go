package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/networkhelper"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func p2Hermetic(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MACH_HOME", filepath.Join(home, "mach"))
	t.Setenv("DOCKER_CONFIG", filepath.Join(home, "docker"))
	t.Setenv("KUBECONFIG", filepath.Join(home, "kube", "config"))
}

func p2Server(t *testing.T) *server {
	t.Helper()
	p2Hermetic(t)
	return &server{root: t.TempDir(), guestAgent: []byte("agent")}
}

func p2Image(t *testing.T, root string) string {
	t.Helper()
	path := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 512), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func p2CreateMachine(t *testing.T, s *server, name string) legacy.Machine {
	t.Helper()
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: name, Distro: "debian", Image: p2Image(t, s.root), Isolated: true}); err != nil {
		t.Fatal(err)
	}
	state, err := legacy.Load(s.root)
	if err != nil || len(state.Machines) != 1 {
		t.Fatalf("machine state: %+v, %v", state, err)
	}
	return state.Machines[0]
}

func p2Code(err error) codes.Code { return status.Code(err) }

func TestP2MachineValidationBranches(t *testing.T) {
	s := p2Server(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	tests := []struct {
		name string
		call func(context.Context) error
		want codes.Code
	}{
		{"clone-canceled", func(ctx context.Context) error {
			_, err := s.CloneMachine(ctx, &api.CloneMachineRequest{Source: "missing", Name: "copy"})
			return err
		}, codes.Canceled},
		{"clone-name", func(ctx context.Context) error {
			_, err := s.CloneMachine(ctx, &api.CloneMachineRequest{Source: "missing", Name: "Bad_Name"})
			return err
		}, codes.InvalidArgument},
		{"clone-protected", func(ctx context.Context) error {
			_, err := s.CloneMachine(ctx, &api.CloneMachineRequest{Source: "missing", Name: "mach-system"})
			return err
		}, codes.FailedPrecondition},
		{"clone-missing", func(ctx context.Context) error {
			_, err := s.CloneMachine(ctx, &api.CloneMachineRequest{Source: "missing", Name: "copy"})
			return err
		}, codes.NotFound},
		{"rename-canceled", func(ctx context.Context) error {
			_, err := s.RenameMachine(ctx, &api.RenameMachineRequest{Name: "missing", NewName: "copy"})
			return err
		}, codes.Canceled},
		{"rename-missing", func(ctx context.Context) error {
			_, err := s.RenameMachine(ctx, &api.RenameMachineRequest{Name: "missing", NewName: "copy"})
			return err
		}, codes.NotFound},
		{"delete-canceled", func(ctx context.Context) error {
			_, err := s.DeleteMachine(ctx, &api.DeleteMachineRequest{Name: "missing"})
			return err
		}, codes.Canceled},
		{"delete-missing", func(ctx context.Context) error {
			_, err := s.DeleteMachine(ctx, &api.DeleteMachineRequest{Name: "missing"})
			return err
		}, codes.NotFound},
		{"default-canceled", func(ctx context.Context) error {
			_, err := s.SetDefaultMachine(ctx, &api.SetDefaultMachineRequest{Name: "missing"})
			return err
		}, codes.Canceled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := p2Code(test.call(p2MapContext(test.name, canceled))); got != test.want {
				t.Fatalf("code=%v, want %v", got, test.want)
			}
		})
	}

	if _, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: "missing", Name: "mach-k8s"}); p2Code(err) != codes.FailedPrecondition {
		t.Fatalf("protected clone code=%v", p2Code(err))
	}
}

// mapContext keeps the canceled context isolated to the one case that needs it.
func p2MapContext(name string, canceled context.Context) context.Context {
	if strings.Contains(name, "canceled") {
		return canceled
	}
	return context.Background()
}

func TestP2MachineValidationWithState(t *testing.T) {
	s := p2Server(t)
	machine := p2CreateMachine(t, s, "alpha")
	tests := []struct {
		name string
		call func() error
		want codes.Code
	}{
		{"clone-collision", func() error {
			_, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: machine.ID, Name: "alpha"})
			return err
		}, codes.AlreadyExists},
		{"clone-unmanaged", func() error {
			_, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: machine.ID, Name: "copy"})
			return err
		}, codes.FailedPrecondition},
		{"rename-invalid", func() error {
			_, err := s.RenameMachine(t.Context(), &api.RenameMachineRequest{Name: "alpha", NewName: "Bad_Name"})
			return err
		}, codes.InvalidArgument},
		{"rename-protected", func() error {
			_, err := s.RenameMachine(t.Context(), &api.RenameMachineRequest{Name: "alpha", NewName: "mach-docker"})
			return err
		}, codes.FailedPrecondition},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := p2Code(test.call()); got != test.want {
				t.Fatalf("code=%v, want %v", got, test.want)
			}
		})
	}
	if _, err := s.SetDefaultMachine(t.Context(), &api.SetDefaultMachineRequest{Name: machine.ID}); err != nil {
		t.Fatalf("set default by id: %v", err)
	}
	state, err := legacy.Load(s.root)
	if err != nil || state.Config.DefaultMachine != machine.Config.Name {
		t.Fatalf("default state=%+v err=%v", state.Config, err)
	}
	if _, err := s.DeleteMachine(t.Context(), &api.DeleteMachineRequest{Name: machine.ID}); p2Code(err) != codes.OK {
		t.Fatalf("delete default code=%v", p2Code(err))
	}
	state, err = legacy.Load(s.root)
	if err != nil || state.Config.DefaultMachine != "" {
		t.Fatalf("deleted default state=%+v err=%v", state.Config, err)
	}
	// The delete case above removes the fixture; this assertion keeps the test
	// honest if a future implementation reports success without doing so.
	if _, err := os.Stat(machine.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted machine directory: %v", err)
	}
}

func TestP2ConfigPatchFormats(t *testing.T) {
	for _, test := range []struct {
		name string
		file string
		data []byte
		key  string
		want string
	}{
		{"yaml-alias", "config.yaml", []byte("default_disk_gb: 4\n"), "default_disk_gib", "default_disk_gb: 9"},
		{"yaml-new", "config.yaml", []byte("default_cpus: 2\n"), "default_machine", "default_machine: vm"},
		{"json", "config.json", []byte(`{"default_disk_gb":4,"extra":9007199254740993}`), "default_disk_gib", `"default_disk_gb": 9`},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, test.file), test.data, 0o640); err != nil {
				t.Fatal(err)
			}
			var value any = "vm"
			if test.key != "default_machine" {
				value = uint64(9)
			}
			if err := patchConfig(root, test.key, value); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(root, test.file))
			if err != nil || !strings.Contains(string(data), test.want) {
				t.Fatalf("patched config=%s, err=%v", data, err)
			}
		})
	}
	for _, data := range []struct {
		name string
		file string
		body []byte
	}{
		{"yaml-invalid", "config.yaml", []byte("[broken")},
		{"json-invalid", "config.json", []byte("null")},
	} {
		t.Run(data.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, data.file), data.body, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := patchConfig(root, "x", "y"); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
	root := t.TempDir()
	path := filepath.Join(root, "atomic")
	if err := writeAtomic(path, []byte("contents"), 0o640); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("atomic file mode=%v, err=%v", info.Mode().Perm(), err)
	}
	if _, err := randomID(); err != nil {
		t.Fatal(err)
	}
}

func TestP2ExportCleanupBranches(t *testing.T) {
	s := p2Server(t)
	machine := p2CreateMachine(t, s, "exporter")
	for _, destination := range []string{"relative.raw", filepath.Join(s.root, "machines", "inside.raw")} {
		if _, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: machine.Config.Name, Destination: destination}); p2Code(err) != codes.InvalidArgument {
			t.Fatalf("destination %q code=%v", destination, p2Code(err))
		}
	}
	destination := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(destination, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: machine.Config.Name, Destination: destination}); p2Code(err) != codes.AlreadyExists {
		t.Fatalf("existing destination code=%v", p2Code(err))
	}

	old := exportCopyDisk
	t.Cleanup(func() { exportCopyDisk = old })
	exportCopyDisk = func(_ context.Context, _ *os.File, target string) (string, error) {
		if err := os.WriteFile(target, []byte("partial"), 0o600); err != nil {
			return "", err
		}
		return "bad-digest", nil
	}
	failed := filepath.Join(t.TempDir(), "failed.raw")
	if _, err := s.ExportMachine(t.Context(), &api.ExportMachineRequest{Name: machine.Config.Name, Destination: failed}); p2Code(err) != codes.DataLoss {
		t.Fatalf("digest mismatch code=%v err=%v", p2Code(err), err)
	}
	for _, path := range []string{failed, failed + ".mach-meta"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed export left %s: %v", path, err)
		}
	}
}

func p2DiskWithMetadata(t *testing.T, root, metadata string) string {
	t.Helper()
	path := filepath.Join(root, "external.raw")
	if err := os.WriteFile(path, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if metadata != "" {
		if err := os.WriteFile(path+".mach-meta", []byte(metadata), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestP2ImportValidationAndRollback(t *testing.T) {
	for _, name := range []string{"Bad_Name", "mach-system", "../escape"} {
		s := p2Server(t)
		if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Name: name, Source: filepath.Join(t.TempDir(), "disk.raw")}); p2Code(err) != codes.InvalidArgument {
			t.Errorf("name %q code=%v", name, p2Code(err))
		}
	}
	for _, test := range []struct {
		name     string
		metadata string
		want     codes.Code
	}{
		{"bad-arch", `{"schema":1,"distro":"debian","architecture":"x86_64","disk_gib":1}`, codes.InvalidArgument},
		{"bad-distro", `{"schema":1,"distro":"Bad_Name","architecture":"aarch64","disk_gib":1}`, codes.InvalidArgument},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := p2Server(t)
			source := p2DiskWithMetadata(t, t.TempDir(), test.metadata)
			if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Name: "imported", Source: source}); p2Code(err) != test.want {
				t.Fatalf("code=%v err=%v", p2Code(err), err)
			}
		})
	}

	s := p2Server(t)
	source := p2DiskWithMetadata(t, t.TempDir(), `{"schema":1,"distro":"debian","architecture":"aarch64","cpus":1,"memory_mib":512,"disk_gib":1}`)
	oldCopy := importCopyDisk
	t.Cleanup(func() { importCopyDisk = oldCopy })
	importCopyDisk = func(_ context.Context, _ *os.File, _ string) (string, error) { return "", errors.New("copy failed") }
	if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Name: "rollback", Source: source}); p2Code(err) != codes.Internal {
		t.Fatalf("copy failure code=%v err=%v", p2Code(err), err)
	}
	if len(s.pendingCreates) != 0 {
		t.Fatalf("pending import reservation=%v", s.pendingCreates)
	}
	entries, err := os.ReadDir(filepath.Join(s.root, "machines"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".vm-import-") {
			t.Fatalf("staging directory survived: %s", entry.Name())
		}
	}

	importCopyDisk = oldCopy
	oldSeed := createMachineImportSeed
	t.Cleanup(func() { createMachineImportSeed = oldSeed })
	createMachineImportSeed = func(_ context.Context, directory, id, _ string, _ []byte, _ []HostShare, _ string) error {
		return os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600)
	}
	imported, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Name: "restored", Source: source})
	if err != nil || imported.GetOperation().GetState() != "imported" {
		t.Fatalf("import after rollback path: %+v, %v", imported, err)
	}
}

func TestP2SeedFailureAndNetworkVariants(t *testing.T) {
	directory := t.TempDir()
	oldBuilder := seedImageBuilder
	t.Cleanup(func() { seedImageBuilder = oldBuilder })
	seedImageBuilder = func(context.Context, string, string) error { return errors.New("hdiutil failed") }
	if err := createAgentSeed(t.Context(), directory, "id", "name", []byte("agent"), nil, ""); err == nil {
		t.Fatal("seed builder failure was ignored")
	}
	if _, err := seedFile(t.Context(), filepath.Join(directory, "missing.iso"), "meta-data"); err == nil {
		t.Fatal("missing seed file accepted")
	}
	for _, share := range []bool{false, true} {
		t.Run(fmt.Sprintf("share-%t", share), func(t *testing.T) {
			dir := t.TempDir()
			seedImageBuilder = func(_ context.Context, seed, _ string) error {
				return os.WriteFile(seed, make([]byte, 512), 0o600)
			}
			if err := createAgentSeed(t.Context(), dir, "id", "name", []byte("agent"), usersShares(share), ""); err != nil {
				t.Fatal(err)
			}
			_, err := os.Stat(filepath.Join(dir, hostShareMarker))
			if share != !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("share marker err=%v", err)
			}
		})
	}
	shared := networkhelper.Network{Mode: "shared", Gateway: p2Addr("192.168.10.1")}
	static := agentNamedNetworkConfig("02:00:00:00:00:01", &shared, "192.168.10.20/24")
	for _, want := range []string{"dhcp4: false", "192.168.10.20/24", "gateway4: \"192.168.10.1\""} {
		if !strings.Contains(static, want) {
			t.Errorf("static config lacks %q", want)
		}
	}
	if got := agentNamedNetworkConfig("02:00:00:00:00:01", nil, ""); !strings.Contains(got, "dhcp4: true") {
		t.Fatalf("nil network did not use DHCP: %s", got)
	}
}

func p2Addr(value string) (address netip.Addr) {
	return netip.MustParseAddr(value)
}

func TestP2NetworkRenderingAndStatus(t *testing.T) {
	p2Hermetic(t)
	for _, test := range []struct {
		hello networkhelper.HelloInfo
		err   error
		avail bool
		msg   string
	}{
		{err: errors.New("helper unavailable"), msg: "helper unavailable"},
		{hello: networkhelper.HelloInfo{Major: 2, Minor: 7, Generation: "42"}, avail: true},
	} {
		got := helperStatus("/tmp/helper.sock", test.hello, test.err)
		if got.GetAvailable() != test.avail || got.GetMessage() != test.msg {
			t.Fatalf("helper status=%+v", got)
		}
		if test.avail && (got.GetVersion() != "2.7" || got.GetGeneration() != "42") {
			t.Fatalf("helper version=%+v", got)
		}
	}

	directory := t.TempDir()
	marker := machineNetworkMarker{Name: "dev", Identity: "dev-v1", MAC: "02:00:00:00:00:01", Address: "192.168.10.20/24"}
	if err := writeMachineNetwork(directory, marker); err != nil {
		t.Fatal(err)
	}
	state := legacy.State{Config: legacy.Config{DataDir: t.TempDir()}, Machines: []legacy.Machine{{ID: "id", Directory: directory, Config: legacy.MachineConfig{Name: "vm"}}}}
	s := &server{workers: workerRegistry{byID: map[string]*managedWorker{}}}
	definition := networkDefinitionProto(s, state, networkhelper.Network{Name: "dev", Identity: "dev-v1", Mode: "shared", MTU: 1500, CIDR: netip.MustParsePrefix("192.168.10.0/24"), Gateway: p2Addr("192.168.10.1"), DHCPStart: p2Addr("192.168.10.2"), DHCPEnd: p2Addr("192.168.10.99"), PoolStart: p2Addr("192.168.10.100"), PoolEnd: p2Addr("192.168.10.200")})
	if definition.GetName() != "dev" || definition.GetCidr() == "" || len(definition.GetMachines()) != 1 {
		t.Fatalf("network definition=%+v", definition)
	}
	if definition.GetMachines()[0].GetName() != "vm" {
		t.Fatalf("network machine=%+v", definition.GetMachines())
	}
	s.setNetworkOrphaned("id", true)
	s.setNetworkOrphaned("id", false)
	if marker, err := networkMarkerForMachine(filepath.Join(t.TempDir(), "missing")); err != nil || marker != nil {
		t.Fatalf("missing marker=%+v err=%v", marker, err)
	}

	ctx, cancel := boundedNetworkContext(nil)
	defer cancel()
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("network context has no deadline")
	}
	if got := networkHelperSocketPath(); got == "" {
		t.Fatal("network helper path is empty")
	}
}

func TestP2MetadataReaders(t *testing.T) {
	dir := t.TempDir()
	modern := filepath.Join(dir, "modern.mach-meta")
	data, err := json.Marshal(machineDiskMetadata{Schema: 1, Distro: "debian", Architecture: "arm64", CPUs: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modern, data, 0o600); err != nil {
		t.Fatal(err)
	}
	metadata, err := readMachineDiskMetadata(modern)
	if err != nil || metadata.Architecture != "arm64" || metadata.CPUs != 2 {
		t.Fatalf("modern metadata=%+v err=%v", metadata, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exclusive"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeExclusive(filepath.Join(dir, "exclusive"), []byte("y"), 0o600); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive overwrite err=%v", err)
	}
	if got, err := canonicalDirectory(dir); err != nil || got == "" {
		t.Fatalf("canonical directory=%q err=%v", got, err)
	}
}
