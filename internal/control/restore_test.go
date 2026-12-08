package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
)

func r1WriteMachine(t *testing.T, root, name, id string, system bool) {
	t.Helper()
	directory := filepath.Join(root, "machines", name)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	systemValue := "false"
	if system {
		systemValue = "true"
	}
	descriptor := `{"id":"` + id + `","config":{"name":"` + name + `","distro":"debian","arch":"arm64","cpus":2,"memory_mb":1024,"disk_gb":8,"is_system":` + systemValue + `},"state":{"state":"Stopped"}}`
	if err := os.WriteFile(filepath.Join(directory, "machine.json"), []byte(descriptor), 0o600); err != nil {
		t.Fatal(err)
	}
}

func r1WriteConfig(t *testing.T, root string, restore bool) {
	t.Helper()
	value := "false"
	if restore {
		value = "true"
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("restore_vms: "+value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func r1RestoreIDs(t *testing.T, s *server) []string {
	t.Helper()
	return s.restoreVMIDs()
}

func TestR1RestoreVMSetRoundTripAtomicPermissionsAndBadInput(t *testing.T) {
	root := t.TempDir()
	if err := writeRestoreVMs(root, []string{"vm-b", "vm-a", "vm-a"}); err != nil {
		t.Fatal(err)
	}
	got, err := readRestoreVMs(root)
	if err != nil || !reflect.DeepEqual(got, []string{"vm-a", "vm-b"}) {
		t.Fatalf("restore set = %v, %v", got, err)
	}
	info, err := os.Stat(restoreVMsPath(root))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("restore set mode = %v, %v", info, err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(root, ".migration-*")); len(leftovers) != 0 {
		t.Fatalf("atomic temporary files remain: %v", leftovers)
	}

	missing := &server{root: t.TempDir()}
	if got := r1RestoreIDs(t, missing); len(got) != 0 {
		t.Fatalf("missing restore set = %v", got)
	}
	root = t.TempDir()
	if err := os.WriteFile(restoreVMsPath(root), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := &server{root: root}
	if got := r1RestoreIDs(t, corrupt); len(got) != 0 {
		t.Fatalf("corrupt restore set = %v", got)
	}
}

func TestR1WorkerReadyAndExitMaintainRestoreSet(t *testing.T) {
	root := t.TempDir()
	s := &server{root: root, workers: workerRegistry{byID: map[string]*managedWorker{}}}
	w := &managedWorker{directory: t.TempDir(), done: make(chan struct{}), readyDone: make(chan struct{})}
	s.workers.byID["r1-user"] = w
	if err := s.workerReady("r1-user", "r1-user", w, "192.0.2.10"); err != nil {
		t.Fatal(err)
	}
	if got := r1RestoreIDs(t, s); !reflect.DeepEqual(got, []string{"r1-user"}) {
		t.Fatalf("ready restore set = %v", got)
	}
	w.stopping = true
	s.finishWorker(context.Background(), w, &api.Machine{Id: "r1-user", Name: "r1-user"}, nil, time.Now())
	if got := r1RestoreIDs(t, s); len(got) != 0 {
		t.Fatalf("stopped restore set = %v", got)
	}

	if err := writeRestoreVMs(root, []string{"r1-crash"}); err != nil {
		t.Fatal(err)
	}
	s = &server{root: root, workers: workerRegistry{byID: map[string]*managedWorker{}}}
	crashed := &managedWorker{done: make(chan struct{})}
	s.workers.byID["r1-crash"] = crashed
	s.finishWorker(context.Background(), crashed, &api.Machine{Id: "r1-crash", Name: "r1-crash"}, errors.New("crashed"), time.Now())
	if got := r1RestoreIDs(t, s); len(got) != 0 {
		t.Fatalf("crashed restore set = %v", got)
	}
}

func TestR1WorkerExitDuringCloseKeepsRestoreSet(t *testing.T) {
	root := t.TempDir()
	if err := writeRestoreVMs(root, []string{"r1-close"}); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, workers: workerRegistry{byID: map[string]*managedWorker{}, closing: true}}
	w := &managedWorker{done: make(chan struct{})}
	s.workers.byID["r1-close"] = w
	s.finishWorker(context.Background(), w, &api.Machine{Id: "r1-close", Name: "r1-close"}, nil, time.Now())
	if got := r1RestoreIDs(t, s); !reflect.DeepEqual(got, []string{"r1-close"}) {
		t.Fatalf("close restore set = %v", got)
	}
}

func TestR1RestoreVMConfigDefaultsAndPersists(t *testing.T) {
	root := t.TempDir()
	s := &server{root: root}
	got, err := s.GetConfig(t.Context(), &api.GetConfigRequest{Key: "restore_vms"})
	if err != nil || got.GetEntries()[0].GetValue() != "true" {
		t.Fatalf("default restore_vms = %v, %v", got, err)
	}
	if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "restore_vms", Value: "false"}); err != nil {
		t.Fatal(err)
	}
	state, err := s.load()
	if err != nil || state.Config.RestoreVMs {
		t.Fatalf("persisted restore_vms = %v, %v", state.Config.RestoreVMs, err)
	}
}

func TestR1StartupRestoreUsesRegularAndDockerPaths(t *testing.T) {
	root := t.TempDir()
	r1WriteConfig(t, root, true)
	r1WriteMachine(t, root, "r1-user", "r1-user", false)
	r1WriteMachine(t, root, "mach-system", "r1-engine", true)
	r1WriteMachine(t, root, "r1-running", "r1-running", false)
	if err := writeRestoreVMs(root, []string{"r1-user", "r1-engine", "r1-running", "r1-missing"}); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, nativeWorkers: true, workers: workerRegistry{byID: map[string]*managedWorker{
		"r1-running": {ready: true},
	}}}
	var regular, docker []string
	oldRegular, oldDocker := restoreStartMachine, restoreStartDockerState
	t.Cleanup(func() { restoreStartMachine, restoreStartDockerState = oldRegular, oldDocker })
	restoreStartMachine = func(_ context.Context, _ *server, machine *api.Machine) error {
		regular = append(regular, machine.GetId())
		return nil
	}
	restoreStartDockerState = func(_ context.Context, _ *server, machine *api.Machine) error {
		docker = append(docker, machine.GetId())
		return nil
	}
	s.restoreOnStartup(t.Context())
	if !reflect.DeepEqual(regular, []string{"r1-user"}) || !reflect.DeepEqual(docker, []string{"r1-engine"}) {
		t.Fatalf("restore calls regular=%v docker=%v", regular, docker)
	}
	if got := r1RestoreIDs(t, s); !reflect.DeepEqual(got, []string{"r1-engine", "r1-running", "r1-user"}) {
		t.Fatalf("startup restore set = %v", got)
	}
	events, err := s.events.snapshot(0)
	if err != nil {
		t.Fatal(err)
	}
	var restored, failed bool
	for _, event := range events {
		restored = restored || event.GetKind() == "vm.restored"
		failed = failed || event.GetKind() == "vm.restore_failed"
	}
	if !restored || !failed {
		t.Fatalf("restore events = %v", events)
	}
}

func TestR1StartupRestoreDisabledAndEphemeralUnrecorded(t *testing.T) {
	root := t.TempDir()
	r1WriteConfig(t, root, false)
	r1WriteMachine(t, root, "r1-user", "r1-user", false)
	if err := writeRestoreVMs(root, []string{"r1-user"}); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, nativeWorkers: true}
	oldRegular := restoreStartMachine
	t.Cleanup(func() { restoreStartMachine = oldRegular })
	called := false
	restoreStartMachine = func(_ context.Context, _ *server, _ *api.Machine) error {
		called = true
		return nil
	}
	s.restoreOnStartup(t.Context())
	if called {
		t.Fatal("restore_vms=false started a VM")
	}
	if got := r1RestoreIDs(t, s); !reflect.DeepEqual(got, []string{"r1-user"}) {
		t.Fatalf("disabled restore set = %v", got)
	}
	oldEphemeral := ephemeralClientOnceCall
	t.Cleanup(func() { ephemeralClientOnceCall = oldEphemeral })
	ephemeralClientOnceCall = func(_ *server, _ context.Context, _ string) (guest.GuestServiceClient, func() error, error) {
		return nil, func() error { return nil }, nil
	}
	ephemeral := &server{root: t.TempDir()}
	_, finish, err := ephemeral.ephemeralClient(t.Context(), "debian")
	if err != nil {
		t.Fatal(err)
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if got := ephemeral.restoreVMIDs(); len(got) != 0 {
		t.Fatalf("ephemeral restore set = %v", got)
	}
	r1WriteConfig(t, root, true)
	called = false
	s.fixtureWorkers = true
	s.restoreOnStartup(t.Context())
	if called {
		t.Fatal("fixture controller restored a VM")
	}
}
