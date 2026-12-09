package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// resFake answers every core-resource call and records lifecycle requests.
type resFake struct {
	dashFake
	err     error
	dns     DNSStatus
	engine  Engine
	state   string
	lines   uint32
	doctor  DoctorReport
	system  SystemStatus
	created CreateMachineRequest
}

func (f *resFake) GetEngine(context.Context, string) (Engine, error) { return f.engine, f.err }
func (f *resFake) EngineLogs(_ context.Context, _ string, lines uint32) (string, error) {
	f.lines = lines
	return "engine log", f.err
}
func (f *resFake) SetEngineState(_ context.Context, _ string, state string) (Operation, error) {
	f.state = state
	return Operation{}, f.err
}
func (f *resFake) DNSStatus(context.Context) (DNSStatus, error) { return f.dns, f.err }
func (f *resFake) SetDNSEnabled(_ context.Context, enabled bool) (DNSStatus, error) {
	f.dns.Enabled = enabled
	return f.dns, nil
}
func (f *resFake) SystemStatus(context.Context) (SystemStatus, error) { return f.system, f.err }
func (f *resFake) Doctor(context.Context) (DoctorReport, error)       { return f.doctor, f.err }
func (f *resFake) CreateMachine(_ context.Context, r CreateMachineRequest) (Operation, error) {
	f.created = r
	return Operation{}, f.err
}

func dashAction(t *testing.T, actions []Action, id string) Action {
	t.Helper()
	for _, a := range actions {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no action %q", id)
	return Action{}
}

func TestEngineResourceDescribeAndActions(t *testing.T) {
	ctx := t.Context()
	f := &resFake{engine: Engine{Name: "docker", State: "running", Version: "28", Primary: true, Clusters: []Cluster{{ID: "k3s", State: "ready"}}}}
	r := newEngineResource(f)
	text, err := r.Describe(ctx, Row{ID: "docker"})
	if err != nil || !strings.Contains(text, "- k3s (ready)") || !strings.Contains(text, "primary: true") {
		t.Fatalf("describe = %q, %v", text, err)
	}
	for _, id := range []string{"engine.start", "engine.stop", "engine.restart"} {
		a := dashAction(t, r.Actions(), id)
		if a.Available(Row{ID: "k3s"}).Enabled || a.Available(Row{ID: "container"}).Enabled || !a.Available(Row{ID: "docker"}).Enabled {
			t.Fatalf("%s availability wrong", id)
		}
		if res, err := a.Execute(ctx, Row{ID: "docker"}, nil); err != nil || !res.Refresh {
			t.Fatalf("%s: %v %v", id, res, err)
		}
	}
	if f.state != "restarted" {
		t.Fatalf("state = %q", f.state)
	}
	logs := dashAction(t, r.Actions(), "engine.logs")
	if logs.Available(Row{ID: "container"}).Enabled || !logs.Available(Row{ID: "k3s"}).Enabled {
		t.Fatal("logs availability")
	}
	if res, err := logs.Execute(ctx, Row{ID: "docker"}, Values{}); err != nil || res.Text != "engine log" || f.lines != 200 {
		t.Fatalf("logs default: %v %v %d", res, err, f.lines)
	}
	if _, err := logs.Execute(ctx, Row{ID: "docker"}, Values{"lines": "50"}); err != nil || f.lines != 50 {
		t.Fatal("logs lines")
	}
	if _, err := logs.Execute(ctx, Row{ID: "docker"}, Values{"lines": "zero"}); err == nil {
		t.Fatal("bad lines accepted")
	}
	if validate := logs.Fields[0].Validate; validate(Values{"lines": "0"}) == nil || validate(Values{"lines": ""}) != nil || validate(Values{"lines": "9"}) != nil {
		t.Fatal("lines validation")
	}
	if r.EmptyState().Title == "" {
		t.Fatal("engine empty state")
	}
	f.err = errors.New("down")
	if _, err := r.Describe(ctx, Row{ID: "docker"}); err == nil {
		t.Fatal("describe error")
	}
	if _, err := logs.Execute(ctx, Row{ID: "docker"}, Values{}); err == nil {
		t.Fatal("logs error")
	}
}

func TestDNSSystemDoctorResources(t *testing.T) {
	ctx := t.Context()
	f := &resFake{
		dns:    DNSStatus{Enabled: true, Reachable: true, Address: "127.0.0.1:53", Resolver: "/etc/resolver/mach"},
		system: SystemStatus{Version: "1.0.0", State: "running", SocketPath: "/s", StartedAt: dashEpoch, ManagedVMCreation: true},
		doctor: DoctorReport{MinimumCPUs: 1, MaximumCPUs: 8, Checks: []DoctorCheck{{Name: "virtualization", State: "ok", Detail: "supported"}}},
	}
	dns := newDNSResource(f)
	if text, err := dns.Describe(ctx, Row{}); err != nil || !strings.Contains(text, "resolver: /etc/resolver/mach") {
		t.Fatalf("dns describe %q %v", text, err)
	}
	toggle := dashAction(t, dns.Actions(), "dns.toggle")
	if res, err := toggle.Execute(ctx, Row{}, nil); err != nil || !res.Refresh || f.dns.Enabled {
		t.Fatalf("toggle: %v %v %v", res, err, f.dns.Enabled)
	}

	system := newSystemResource(f)
	if text, err := system.Describe(ctx, Row{}); err != nil || !strings.Contains(text, "managed VM creation: true") {
		t.Fatalf("system describe %q %v", text, err)
	}
	if res, err := dashAction(t, system.Actions(), "system.doctor").Execute(ctx, Row{}, nil); err != nil || !strings.Contains(res.Text, "virtualization: ok — supported") {
		t.Fatalf("system doctor %v %v", res, err)
	}
	if res, _ := dashAction(t, system.GlobalActions(), "system.events").Execute(ctx, Row{}, nil); !strings.Contains(res.Text, ":events") {
		t.Fatal("events hint")
	}

	doctor := newDoctorResource(f)
	if rows, err := doctor.List(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("doctor rows %v %v", rows, err)
	}
	if text, err := doctor.Describe(ctx, Row{}); err != nil || !strings.Contains(text, "maximum CPUs: 8") {
		t.Fatal("doctor describe")
	}
	if res, err := dashAction(t, doctor.Actions(), "doctor.run").Execute(ctx, Row{}, nil); err != nil || res.Text == "" {
		t.Fatal("doctor run")
	}
	if doctor.EmptyState().NextAction == "" {
		t.Fatal("doctor empty state")
	}

	f.err = errors.New("down")
	for name, call := range map[string]func() error{
		"dns describe":    func() error { _, err := dns.Describe(ctx, Row{}); return err },
		"dns toggle":      func() error { _, err := toggle.Execute(ctx, Row{}, nil); return err },
		"system list":     func() error { _, err := system.List(ctx); return err },
		"system describe": func() error { _, err := system.Describe(ctx, Row{}); return err },
		"system doctor": func() error {
			_, err := dashAction(t, system.Actions(), "system.doctor").Execute(ctx, Row{}, nil)
			return err
		},
		"doctor list":     func() error { _, err := doctor.List(ctx); return err },
		"doctor describe": func() error { _, err := doctor.Describe(ctx, Row{}); return err },
		"doctor run": func() error {
			_, err := dashAction(t, doctor.Actions(), "doctor.run").Execute(ctx, Row{}, nil)
			return err
		},
	} {
		if call() == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestHelperDescription(t *testing.T) {
	for helper, want := range map[HelperStatus]string{
		{}:                                 "unavailable",
		{Message: "not installed"}:         "unavailable — not installed",
		{Available: true}:                  "healthy",
		{Available: true, Version: "0.29"}: "healthy (0.29)",
	} {
		if got := helperDescription(helper); got != want {
			t.Errorf("helperDescription(%+v) = %q, want %q", helper, got, want)
		}
	}
}

func TestEventResourceActionsAndClear(t *testing.T) {
	ctx := t.Context()
	r := newEventResource()
	r.SetEvents([]Event{{Sequence: 1, OccurredAt: dashEpoch, Kind: "machine.started", Resource: "debian", Message: "booted"}, {Sequence: 2, Kind: "engine.stopped"}})
	if text, err := r.Describe(ctx, Row{ID: "1"}); err != nil || !strings.Contains(text, "message: booted") {
		t.Fatalf("describe %q %v", text, err)
	}
	if _, err := r.Describe(ctx, Row{ID: "9"}); err == nil {
		t.Fatal("missing event")
	}
	r.SetFilter(" Machine ")
	if r.Filter() != "machine" {
		t.Fatal("filter normalised")
	}
	dashAction(t, r.Actions(), "events.follow").Execute(ctx, Row{}, nil)
	if r.Follow() {
		t.Fatal("follow toggled off")
	}
	dashAction(t, r.Actions(), "events.clear").Execute(ctx, Row{}, nil)
	// The root re-feeds its history on refresh; cleared events stay cleared.
	r.SetEvents([]Event{{Sequence: 1}, {Sequence: 2}, {Sequence: 3, Kind: "machine.created"}})
	r.SetFilter("")
	if rows, _ := r.List(ctx); len(rows) != 1 || rows[0].ID != "3" {
		t.Fatalf("after clear rows = %v", rows)
	}
	if r.EmptyState().Title == "" {
		t.Fatal("events empty state")
	}
}

func TestVMResourceFormsAndPrimary(t *testing.T) {
	ctx := t.Context()
	f := &resFake{dashFake: *defaultDashFake()}
	r := newDashboardVMResource(f)
	if r.PrimaryAction(Row{State: "running"}) != "vm.shell" || r.PrimaryAction(Row{State: "stopped"}) != "" {
		t.Fatal("primary action")
	}
	create := dashAction(t, r.GlobalActions(), "vm.create")
	values := Values{"distro": "debian", "name": " box ", "cpus": "2", "memory": "1024", "disk": "10", "network": "dev", "share-users": "true", "isolated": "false"}
	if res, err := create.Execute(ctx, Row{}, values); err != nil || !res.Refresh {
		t.Fatalf("create %v %v", res, err)
	}
	want := CreateMachineRequest{Name: "box", Distro: "debian", Network: "dev", ShareUsers: true, CPUs: 2, MemoryMiB: 1024, DiskGiB: 10}
	if f.created != want {
		t.Fatalf("created = %+v", f.created)
	}
	for _, bad := range []Values{{}, {"distro": "d", "cpus": "x"}, {"distro": "d", "memory": "0"}, {"distro": "d", "disk": "-1"}} {
		if _, err := create.Execute(ctx, Row{}, bad); err == nil {
			t.Errorf("create accepted %v", bad)
		}
	}
	check := positiveUintField("cpus", 32)
	if check(Values{}) != nil || check(Values{"cpus": "4"}) != nil || check(Values{"cpus": "0"}) == nil || check(Values{"cpus": "x"}) == nil {
		t.Fatal("positiveUintField")
	}
	source := logFields()[0].Validate
	for _, ok := range []MachineLogSource{MachineLogWorker, MachineLogConsole, MachineLogPreviousConsole} {
		if source(Values{"source": string(ok)}) != nil {
			t.Errorf("source %q rejected", ok)
		}
	}
	if source(Values{"source": "nope"}) == nil {
		t.Fatal("bad source accepted")
	}
	f.logs = &dashText{chunks: []string{"x"}}
	logs := dashAction(t, r.Actions(), "vm.logs")
	if res, err := logs.Execute(ctx, Row{ID: "debian"}, Values{"source": "worker", "follow": "true"}); err != nil || res.Stream == nil {
		t.Fatal("logs stream")
	}
	f.actionErr = errors.New("no logs")
	if _, err := logs.Execute(ctx, Row{ID: "debian"}, Values{}); err == nil {
		t.Fatal("logs error")
	}
	_ = time.Second
}
