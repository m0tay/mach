package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// createScript scripts the optional create-defaults and progress interfaces
// of dashFake. hold, when non-nil, keeps the create running until closed.
type createScript struct {
	defaults CreateDefaults
	phases   []CreateProgress
	hold     chan struct{}
	requests []CreateMachineRequest
}

func (f *dashFake) CreateDefaults(context.Context) (CreateDefaults, error) {
	return f.create.defaults, nil
}

func (f *dashFake) CreateMachineWithProgress(_ context.Context, r CreateMachineRequest, progress func(CreateProgress)) (Operation, error) {
	f.mu.Lock()
	f.create.requests = append(f.create.requests, r)
	phases, hold := f.create.phases, f.create.hold
	f.mu.Unlock()
	for _, p := range phases {
		progress(p)
	}
	if hold != nil {
		<-hold
	}
	return Operation{}, f.actionErr
}

func (f *dashFake) createRequests() []CreateMachineRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]CreateMachineRequest(nil), f.create.requests...)
}

func compareGolden(t *testing.T, name, frame string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *updateDashGolden {
		if err := os.WriteFile(path, []byte(frame+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update-dashboard)", err)
	}
	if got := frame + "\n"; got != string(want) {
		t.Fatalf("frame differs from %s:\n%s", path, got)
	}
}

func TestCreateFormPrefillsAndSubmits(t *testing.T) {
	b := defaultDashFake()
	b.create.defaults = CreateDefaults{Distro: "ubuntu", CPUs: 4, MemoryMiB: 4096, DiskGiB: 40}
	b.create.hold = make(chan struct{})
	b.create.phases = []CreateProgress{{Phase: "Downloading image", BytesDone: 5 << 20, BytesPerSecond: 2 << 20}}
	d := readyDash(t, b, Options{})
	d.press("n")
	d.wantScreen("New VM", "Debian 12", "Ubuntu 24.04 LTS", "Stable and conservative", "4096", "enter create")
	compareGolden(t, "create_form_plain_80x24", d.screen())

	d.press("right") // ubuntu is preselected from config; move on to fedora
	d.press("tab")
	d.typeText("dev")
	d.press("tab", "backspace", "2", "tab", "tab", "tab", "space")
	d.wantScreen("[x]", "Guest commands can read your host files.")
	d.press("enter")
	d.wantScreen("creating dev", "Downloading image  5.0 MiB · 2.0 MiB/s")
	compareGolden(t, "create_progress_plain_80x24", d.screen())
	close(b.create.hold)
	d.settle()
	d.rejectScreen("Downloading image")
	got := b.createRequests()
	want := CreateMachineRequest{Name: "dev", Distro: "fedora", CPUs: 2, MemoryMiB: 4096, DiskGiB: 40, ShareUsers: true}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("requests = %+v, want %+v", got, want)
	}
}

func TestCreateFormDefaultsToDebianWithoutConfig(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.press("n")
	if form := d.m.overlays.top().(*formModel); form.value("distro") != "debian" || form.value("cpus") != "" {
		t.Fatalf("unexpected defaults: %v", form.values)
	}
	d.press("esc")
	b := defaultDashFake()
	b.create.defaults = CreateDefaults{Distro: "no-such-distro"}
	d = readyDash(t, b, Options{})
	d.press("n")
	if form := d.m.overlays.top().(*formModel); form.value("distro") != "debian" {
		t.Fatalf("unknown configured distro must fall back: %v", form.values)
	}
}

func TestCreateFormBadgeAndCompactSelect(t *testing.T) {
	f := newForm([]Field{{Name: "distro", Label: "Distro", Kind: FieldSelect, Default: "a", Options: []FieldOption{
		{Value: "a", Label: "Alpha", Description: "first"}, {Value: "b", Label: "Beta", Description: "second", Badge: "experimental"},
	}}, {Name: "x", Label: "X", Kind: FieldText}})
	if view := f.view(60, 20, plainTheme()); !strings.Contains(view, "Beta") || !strings.Contains(view, "experimental") {
		t.Fatalf("badge missing:\n%s", view)
	}
	f.focused = 1
	if view := f.view(60, 3, plainTheme()); !strings.Contains(view, "‹ Alpha ›") {
		t.Fatalf("cramped select must collapse:\n%s", view)
	}
}

func TestSystemVMIsHiddenUntilToggled(t *testing.T) {
	b := defaultDashFake()
	b.machines = append([]Machine{{Name: "mach-system", State: "running", Distro: "debian", System: true}}, b.machines...)
	d := readyDash(t, b, Options{})
	d.rejectScreen("mach-system")
	d.wantScreen("debian (default)")
	d.press("a")
	d.wantScreen("show Mach VM")
	d.press("esc", "S")
	d.advance(dashboardInvalidateDelay)
	d.wantScreen("mach-system (Mach)")
	d.press("a")
	d.wantScreen("hide Mach VM")
	d.press("esc")
	rows := d.m.currentView().table.rows
	if rows[len(rows)-1].ID != "mach-system" || !rows[len(rows)-1].Muted {
		t.Fatalf("system VM must sort last and be muted: %+v", rows)
	}
	d.press("G")
	d.advance(dashboardDetailDelay)
	d.press("D") // remove is unavailable on the system VM
	d.wantScreen("system VMs cannot be deleted")
	compareGolden(t, "system_vm_plain_80x24", d.screen())
	d.press("S")
	d.advance(dashboardInvalidateDelay)
	d.rejectScreen("mach-system")
}

func TestEmptyVMListPointsAtCreate(t *testing.T) {
	b := defaultDashFake()
	b.machines = []Machine{{Name: "mach-system", State: "running", System: true}}
	d := readyDash(t, b, Options{})
	d.wantScreen("No VMs yet", fmt.Sprint("Press n to create your first VM"))
}

// resFake records the plain request; the progress variant must agree.
func (f *resFake) CreateMachineWithProgress(ctx context.Context, r CreateMachineRequest, _ func(CreateProgress)) (Operation, error) {
	return f.CreateMachine(ctx, r)
}

type plainCreate struct {
	DashboardBackend
	got CreateMachineRequest
}

func (p *plainCreate) CreateMachine(_ context.Context, r CreateMachineRequest) (Operation, error) {
	p.got = r
	return Operation{}, nil
}

func TestCreateFallsBackWithoutProgress(t *testing.T) {
	p := &plainCreate{}
	create := dashAction(t, newDashboardVMResource(p).GlobalActions(), "vm.create")
	if _, err := create.Execute(t.Context(), Row{}, Values{"distro": "debian"}); err != nil || p.got.Distro != "debian" {
		t.Fatalf("fallback create: %v %+v", err, p.got)
	}
	if got := formatBytes(512); got != "512 B" {
		t.Fatalf("formatBytes = %q", got)
	}
	reportProgress(t.Context(), CreateProgress{Phase: "ignored outside an operation"})
}
