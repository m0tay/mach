package control

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func p4LaunchFixture(t *testing.T) (root, home string, calls *[]string, loaded *bool) {
	t.Helper()
	base := t.TempDir()
	bin := filepath.Join(base, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"machd", "mach-agent"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root, home = filepath.Join(base, "state"), filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	var recorded []string
	isLoaded := false
	oldExecutable, oldHome, oldCommand, oldAvailable := currentExecutable, currentUserHome, launchctlCommand, launchdAvailable
	currentExecutable = func() (string, error) { return filepath.Join(bin, "machd"), nil }
	currentUserHome = func() (string, error) { return home, nil }
	launchdAvailable = func() bool { return true }
	launchctlCommand = func(_ context.Context, args ...string) error {
		recorded = append(recorded, strings.Join(args, " "))
		switch args[0] {
		case "print":
			if isLoaded {
				return nil
			}
			return errors.New("not loaded")
		case "bootout":
			isLoaded = false
		case "bootstrap":
			isLoaded = true
		}
		return nil
	}
	t.Cleanup(func() {
		currentExecutable, currentUserHome, launchctlCommand, launchdAvailable = oldExecutable, oldHome, oldCommand, oldAvailable
	})
	return root, home, &recorded, &isLoaded
}

func TestP4LaunchAgentLifecycleWithFakeLaunchctl(t *testing.T) {
	root, home, calls, loaded := p4LaunchFixture(t)
	if err := changeLaunchAgent(t.Context(), root, "install", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "run")); err != nil {
		t.Fatalf("socket directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "logs")); err != nil {
		t.Fatalf("log directory: %v", err)
	}
	if err := changeLaunchAgent(t.Context(), root, "start", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
	if err := changeLaunchAgent(t.Context(), root, "stop", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
	if *loaded {
		t.Fatal("stop left launch agent loaded")
	}
	if err := changeLaunchAgent(t.Context(), root, "restart", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
	if !*loaded {
		t.Fatal("restart did not bootstrap launch agent")
	}
	if err := changeLaunchAgent(t.Context(), root, "uninstall", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plist after uninstall: %v", err)
	}
	if got := strings.Join(*calls, "|"); !strings.Contains(got, "bootout") || !strings.Contains(got, "bootstrap") {
		t.Fatalf("launchctl calls = %q", got)
	}
}

func TestP4LaunchAgentGuardAndUpgradeErrors(t *testing.T) {
	root, home, _, loaded := p4LaunchFixture(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := changeLaunchAgent(canceled, root, "install", controllerLaunchAgent); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled install = %v", err)
	}
	if err := changeLaunchAgent(t.Context(), root, "start", controllerLaunchAgent); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("start without plist = %v", err)
	}
	*loaded = true
	if err := changeLaunchAgent(t.Context(), root, "install", menuLaunchAgent); err == nil || !strings.Contains(err.Error(), "loaded without") {
		t.Fatalf("loaded without plist = %v", err)
	}
	*loaded = false
	plistPath := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := launchAgentPlist("/old/bin/machd", root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := changeLaunchAgent(t.Context(), root, "start", controllerLaunchAgent); err == nil || !strings.Contains(err.Error(), "older executable") {
		t.Fatalf("old start = %v", err)
	}
	if err := changeLaunchAgent(t.Context(), root, "install", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
	newData, err := os.ReadFile(plistPath)
	if err != nil || bytesEqualP4(newData, old) {
		t.Fatalf("upgrade plist changed=%v err=%v", !bytesEqualP4(newData, old), err)
	}
	if err := changeLaunchAgent(t.Context(), root, "uninstall", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
}

func bytesEqualP4(a, b []byte) bool { return string(a) == string(b) }

func TestP4EphemeralTemplateFailuresAndRetry(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "templates", "debian")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"{", `{ "machine_id": "x" }`, `{"machine_id":"x","cpus":0,"memory_mib":1}`} {
		if err := os.WriteFile(filepath.Join(dir, "template.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := loadEphemeralTemplate(root, "debian"); status.Code(err) != codes.FailedPrecondition {
			t.Errorf("template %q: %v", data, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "template.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "template.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadEphemeralTemplate(root, "debian"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("template directory: %v", err)
	}

	old := ephemeralClientOnceCall
	t.Cleanup(func() { ephemeralClientOnceCall = old })
	calls := 0
	ephemeralClientOnceCall = func(*server, context.Context, string) (guest.GuestServiceClient, func() error, error) {
		calls++
		if calls == 1 {
			return nil, nil, errAgentStartupTimeout
		}
		return nil, func() error { return nil }, nil
	}
	s := &server{}
	if _, finish, err := s.ephemeralClient(t.Context(), "debian"); err != nil || finish == nil || calls != 2 {
		t.Fatalf("retry calls=%d finish=%v err=%v", calls, finish != nil, err)
	} else if err := finish(); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	calls = 0
	ephemeralClientOnceCall = func(*server, context.Context, string) (guest.GuestServiceClient, func() error, error) {
		calls++
		return nil, nil, errAgentStartupTimeout
	}
	if _, _, err := s.ephemeralClient(canceled, "debian"); !errors.Is(err, errAgentStartupTimeout) || calls != 1 {
		t.Fatalf("canceled retry calls=%d err=%v", calls, err)
	}
}

func TestP4RecoverEphemeralSocketTypeError(t *testing.T) {
	root := t.TempDir()
	scratch := filepath.Join(root, "run", "ephemeral-bad")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	lease, err := openEphemeralLease(scratch, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(GuestSocketPath(root, "ephemeral-bad"), []byte("not a socket"), 0o600); err != nil {
		lease.Close()
		t.Fatal(err)
	}
	lease.Close()
	if err := recoverEphemeralScratch(root); err == nil || !strings.Contains(err.Error(), "refuse to replace non-socket") {
		t.Fatalf("socket type recovery = %v", err)
	}
}

func TestP4RestoreInputAndNamedMachineEdges(t *testing.T) {
	root := t.TempDir()
	for _, data := range []string{`{"id":1}`, `null`, `[""]`, `["  "]`} {
		if err := os.WriteFile(restoreVMsPath(root), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readRestoreVMs(root); err == nil {
			t.Errorf("accepted restore data %s", data)
		}
	}
	if err := writeRestoreVMs(root, []string{"b", "", "a", "a", "  "}); err != nil {
		t.Fatal(err)
	}
	got, err := readRestoreVMs(root)
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("normalized restore set=%v err=%v", got, err)
	}
	fileRoot := filepath.Join(t.TempDir(), "root")
	if err := os.WriteFile(fileRoot, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeRestoreVMs(fileRoot, []string{"x"}); err == nil {
		t.Fatal("writeRestoreVMs accepted a file root")
	}
	if (&server{}).restoreVMIDs() != nil {
		t.Fatal("empty server returned restore IDs")
	}

	r1WriteConfig(t, root, true)
	r1WriteMachine(t, root, "p4-user", "p4-id", false)
	s := &server{root: root}
	old := restoreStartMachine
	t.Cleanup(func() { restoreStartMachine = old })
	called := ""
	restoreStartMachine = func(_ context.Context, _ *server, machine *api.Machine) error {
		called = machine.GetId()
		return nil
	}
	machine := &api.Machine{Id: "p4-id", Name: "p4-user"}
	if err := restoreNamedMachine(t.Context(), s, machine); err != nil || called != "p4-id" {
		t.Fatalf("plain restore err=%v called=%q", err, called)
	}
	if err := restoreNamedMachine(t.Context(), s, &api.Machine{Id: "missing"}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing restore = %v", err)
	}
	badContext, cancel := context.WithCancel(t.Context())
	cancel()
	if err := restoreNamedMachine(badContext, s, machine); err != nil {
		t.Fatalf("plain restore should not need context: %v", err)
	}
}

type p4Listener struct {
	started chan<- struct{}
	closed  chan struct{}
	once    sync.Once
}

func (l *p4Listener) Accept() (net.Conn, error) {
	if l.started != nil {
		select {
		case l.started <- struct{}{}:
		default:
		}
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *p4Listener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *p4Listener) Addr() net.Addr { return p4Addr("p4") }

type p4Addr string

func (a p4Addr) Network() string { return "p4" }
func (a p4Addr) String() string  { return string(a) }

func TestP4ServeLifecycleAndDeadlineGuard(t *testing.T) {
	root := t.TempDir()
	started := make(chan struct{}, 1)
	var listeners []*p4Listener
	oldActivated, oldListen := serverActivatedListener, serverListenLocal
	t.Cleanup(func() { serverActivatedListener, serverListenLocal = oldActivated, oldListen })
	serverActivatedListener = func(string) (net.Listener, error) { return nil, nil }
	serverListenLocal = func(string) (net.Listener, error) {
		listener := &p4Listener{started: started, closed: make(chan struct{})}
		listeners = append(listeners, listener)
		return listener, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, root, true) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("serve did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serve did not stop")
	}
	if len(listeners) != 2 {
		t.Fatalf("listeners = %d, want control and fd", len(listeners))
	}
	if _, err := requireDeadline(context.Background(), nil, nil, func(context.Context, any) (any, error) { return nil, nil }); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing deadline = %v", err)
	}
}
