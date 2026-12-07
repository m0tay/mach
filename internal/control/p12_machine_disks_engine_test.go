package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/applecontainer"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestP12MachineDiskPathHelpers(t *testing.T) {
	root := t.TempDir()
	if got, err := machineDirectoryRoot(filepath.Join(root, "machines")); err != nil || got == "" {
		t.Fatalf("machineDirectoryRoot = %q, %v", got, err)
	}
	for _, path := range []string{"", "relative", root + "/machines/../other"} {
		if _, err := machineDirectoryRoot(path); err == nil {
			t.Errorf("machineDirectoryRoot(%q) accepted", path)
		}
	}
	symlink := filepath.Join(root, "link")
	if err := os.Symlink(root, symlink); err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalDirectory(filepath.Join(symlink, "missing")); err == nil {
		t.Fatal("missing canonical directory accepted")
	}
	if _, _, err := externalDestination(filepath.Join(root, "machines", "out.raw"), filepath.Join(root, "machines")); err == nil {
		t.Fatal("owned export destination accepted")
	}
	for _, path := range []string{"", "relative", root + "/x/../y"} {
		if _, _, err := externalDestination(path); err == nil {
			t.Errorf("externalDestination(%q) accepted", path)
		}
	}
	for _, path := range []string{"", "relative", root + "/x/../y"} {
		if _, _, _, err := openExternalDisk(path); err == nil {
			t.Errorf("openExternalDisk(%q) accepted", path)
		}
	}
}

func TestP12MachineDiskMetadataCases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "disk.raw.mach-meta")
	cases := []struct {
		name string
		data any
		want string
		code bool
	}{
		{"missing", nil, "", false},
		{"modern", machineDiskMetadata{Schema: 1, Distro: "debian", Architecture: "aarch64"}, "debian", false},
		{"legacy", legacyMachineDiskMetadata{Distro: "alpine", Arch: "arm64"}, "alpine", false},
		{"bad-schema", map[string]any{"schema": 2}, "", true},
		{"bad-json", nil, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(path)
			if tc.name == "missing" {
				got, err := readMachineDiskMetadata(path)
				if err != nil || got != (machineDiskMetadata{}) {
					t.Fatalf("missing = %#v, %v", got, err)
				}
				return
			}
			var data []byte
			if tc.name == "bad-json" {
				data = []byte("{")
			} else {
				var err error
				data, err = json.Marshal(tc.data)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readMachineDiskMetadata(path)
			if (err != nil) != tc.code || (!tc.code && got.Distro != tc.want) {
				t.Fatalf("metadata = %#v, %v", got, err)
			}
		})
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 64<<10+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readMachineDiskMetadata(path); err == nil {
		t.Fatal("oversized metadata accepted")
	}
}

func TestP12MachineDiskValidation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "machines", "vm")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disk.raw"), make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	machine := legacy.Machine{ID: "id", Directory: dir, Config: legacy.MachineConfig{Name: "vm"}}
	state := legacy.State{Config: legacy.Config{MachinesDir: filepath.Join(root, "machines")}, Machines: []legacy.Machine{machine}}
	disk, identity, err := openManagedMachineDisk(state, &machine)
	if err != nil {
		t.Fatal(err)
	}
	disk.Close()
	if !aliasesManagedDisk(state, identity) {
		t.Fatal("managed disk was not recognized")
	}
	for _, bad := range []legacy.Machine{
		{Directory: filepath.Join(root, "missing"), Config: legacy.MachineConfig{Name: "vm"}},
		{Directory: root, Config: legacy.MachineConfig{Name: "other"}},
	} {
		if _, _, err := openManagedMachineDisk(state, &bad); err == nil {
			t.Errorf("bad machine %#v accepted", bad)
		}
	}
	if firstNonzero(0, 0, 7) != 7 || firstNonzero32(0, 3) != 3 || firstNonzero() != 0 || firstNonzero32() != 0 {
		t.Fatal("firstNonzero selection failed")
	}
	if got := findUserMachine(state, "VM"); got == nil || got.ID != "id" {
		t.Fatalf("findUserMachine = %#v", got)
	}
	state.Machines[0].State.Name = "running"
	if findUserMachine(state, "nope") != nil {
		t.Fatal("unknown machine found")
	}
}

func TestP12EngineAPIUnavailableAndValidation(t *testing.T) {
	s := &server{root: t.TempDir()}
	oldInspect, oldSet := appleContainerInspect, appleContainerSetRunning
	t.Cleanup(func() { appleContainerInspect, appleContainerSetRunning = oldInspect, oldSet })
	appleContainerInspect = func(context.Context, bool) (applecontainer.Snapshot, error) {
		return applecontainer.Snapshot{}, applecontainer.ErrUnavailable
	}
	appleContainerSetRunning = func(context.Context, bool) (applecontainer.Snapshot, error) {
		return applecontainer.Snapshot{}, applecontainer.ErrUnavailable
	}
	if _, err := s.GetEngine(t.Context(), &api.GetEngineRequest{Name: "nope"}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown engine: %v", err)
	}
	if _, err := s.GetEngine(t.Context(), &api.GetEngineRequest{Name: "container"}); status.Code(err) != codes.Unavailable {
		t.Fatalf("container: %v", err)
	}
	for _, req := range []*api.SetEngineStateRequest{{Name: "nope", DesiredState: "running"}, {Name: "container", DesiredState: "paused"}} {
		_, err := s.SetEngineState(t.Context(), req)
		if status.Code(err) != codes.NotFound && status.Code(err) != codes.InvalidArgument {
			t.Fatalf("SetEngineState(%v): %v", req, err)
		}
	}
	if status.Code(engineError(t.Context(), applecontainer.ErrUnavailable)) != codes.Unavailable {
		t.Fatal("unavailable error was not mapped")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if status.Code(engineError(ctx, errors.New("ordinary"))) != codes.Canceled {
		t.Fatal("context error was not preferred")
	}
	if got := dockerOperation("running").GetOperation().GetState(); got != "running" {
		t.Fatalf("docker operation = %q", got)
	}
	appleContainerInspect = func(context.Context, bool) (applecontainer.Snapshot, error) {
		return applecontainer.Snapshot{Version: "1", State: "running", Compatible: true, Clusters: []applecontainer.Cluster{{ID: "c1", Status: struct {
			State string `json:"state"`
		}{State: "ready"}}}}, nil
	}
	got, err := s.GetEngine(t.Context(), &api.GetEngineRequest{Name: "container", IncludeClusters: true})
	if err != nil || got.GetEngine().GetClusters()[0].GetId() != "c1" {
		t.Fatalf("container snapshot = %+v, %v", got, err)
	}
	for _, snapshot := range []applecontainer.Snapshot{
		{State: "stopped", Compatible: false, Diagnostic: "old"},
		{State: "stopped", Compatible: true},
	} {
		appleContainerSetRunning = func(context.Context, bool) (applecontainer.Snapshot, error) { return snapshot, nil }
		_, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "container", DesiredState: "running"})
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("container snapshot %+v: %v", snapshot, err)
		}
	}
	appleContainerSetRunning = func(context.Context, bool) (applecontainer.Snapshot, error) {
		return applecontainer.Snapshot{State: "running", Compatible: true}, nil
	}
	if got, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "container", DesiredState: "running"}); err != nil || got.GetOperation().GetState() != "running" {
		t.Fatalf("container running = %+v, %v", got, err)
	}
}

func TestP12ProvisionHelpers(t *testing.T) {
	if _, ok := provisionEngineMachine([]legacy.Machine{{Config: legacy.MachineConfig{Name: "other"}}}); ok {
		t.Fatal("unrelated machine selected")
	}
	for _, chunk := range [][]byte{[]byte("abc"), []byte(strings.Repeat("z", engineProvisionStderrLimit+5))} {
		got := appendEngineProvisionStderr([]byte("prefix"), chunk)
		if len(got) > engineProvisionStderrLimit {
			t.Fatalf("stderr length %d", len(got))
		}
	}
	badRoot := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(badRoot, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: badRoot}
	if err := s.provisionEngine(t.Context()); err == nil {
		t.Fatal("provision with missing state succeeded")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := s.waitForEngineGuest(ctx); status.Code(err) != codes.Unavailable {
		t.Fatalf("wait canceled = %v", err)
	}
}
