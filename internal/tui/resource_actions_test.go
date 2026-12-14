package tui

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

type resourceBackend struct {
	machines []Machine
	machine  map[string]Machine
	networks NetworkList
	network  map[string]Network
	engines  []Engine
	engine   map[string]Engine
	dns      DNSStatus
	system   SystemStatus
	doctor   DoctorReport

	machineList MachineListRequest
	gotMachine  string
	create      CreateMachineRequest
	clone       CloneMachineRequest
	rename      RenameMachineRequest
	stop        StopMachineRequest
	deleted     DeleteMachineRequest
	started     string
	restarted   string
	defaultM    string
	log         MachineLogRequest
	transfer    TransferRequest
	uploaded    bool
	download    bool
	engineOp    struct{ name, state string }
	engineLog   struct {
		name  string
		lines uint32
	}
	dnsSet *bool
}

func (b *resourceBackend) ListMachines(_ context.Context, request MachineListRequest) ([]Machine, error) {
	b.machineList = request
	return b.machines, nil
}
func (b *resourceBackend) GetMachine(_ context.Context, name string) (Machine, error) {
	b.gotMachine = name
	return b.machine[name], nil
}
func (b *resourceBackend) CreateMachine(_ context.Context, request CreateMachineRequest) (Operation, error) {
	b.create = request
	return Operation{}, nil
}
func (b *resourceBackend) CloneMachine(_ context.Context, request CloneMachineRequest) (Operation, error) {
	b.clone = request
	return Operation{}, nil
}
func (b *resourceBackend) RenameMachine(_ context.Context, request RenameMachineRequest) (Operation, error) {
	b.rename = request
	return Operation{}, nil
}
func (b *resourceBackend) StartMachine(_ context.Context, name string) (Operation, error) {
	b.started = name
	return Operation{}, nil
}
func (b *resourceBackend) StopMachine(_ context.Context, request StopMachineRequest) (Operation, error) {
	b.stop = request
	return Operation{}, nil
}
func (b *resourceBackend) RestartMachine(_ context.Context, name string) (Operation, error) {
	b.restarted = name
	return Operation{}, nil
}
func (b *resourceBackend) DeleteMachine(_ context.Context, request DeleteMachineRequest) (Operation, error) {
	b.deleted = request
	return Operation{}, nil
}
func (b *resourceBackend) SetDefaultMachine(_ context.Context, name string) (Machine, error) {
	b.defaultM = name
	return Machine{Name: name, Default: true}, nil
}
func (b *resourceBackend) MachineLogs(_ context.Context, request MachineLogRequest) (TextStream, error) {
	b.log = request
	return &scriptedTextStream{}, nil
}
func (*resourceBackend) ShellCommand(string) *exec.Cmd                       { return nil }
func (b *resourceBackend) ListNetworks(context.Context) (NetworkList, error) { return b.networks, nil }
func (b *resourceBackend) GetNetwork(_ context.Context, name string) (Network, error) {
	return b.network[name], nil
}
func (b *resourceBackend) ListEngines(context.Context) ([]Engine, error) { return b.engines, nil }
func (b *resourceBackend) GetEngine(_ context.Context, name string) (Engine, error) {
	return b.engine[name], nil
}
func (b *resourceBackend) SetEngineState(_ context.Context, name, state string) (Operation, error) {
	b.engineOp.name, b.engineOp.state = name, state
	return Operation{}, nil
}
func (b *resourceBackend) EngineLogs(_ context.Context, name string, lines uint32) (string, error) {
	b.engineLog.name, b.engineLog.lines = name, lines
	return "journal", nil
}
func (b *resourceBackend) DNSStatus(context.Context) (DNSStatus, error) { return b.dns, nil }
func (b *resourceBackend) SetDNSEnabled(_ context.Context, enabled bool) (DNSStatus, error) {
	b.dnsSet = &enabled
	b.dns.Enabled = enabled
	return b.dns, nil
}
func (b *resourceBackend) SystemStatus(context.Context) (SystemStatus, error) { return b.system, nil }
func (b *resourceBackend) Doctor(context.Context) (DoctorReport, error)       { return b.doctor, nil }
func (*resourceBackend) WatchEvents(context.Context, uint64) (EventStream, error) {
	return nil, errors.New("not used")
}
func (b *resourceBackend) Upload(_ context.Context, request TransferRequest) (Operation, error) {
	b.transfer, b.uploaded = request, true
	return Operation{}, nil
}
func (b *resourceBackend) Download(_ context.Context, request TransferRequest) (Operation, error) {
	b.transfer, b.download = request, true
	return Operation{}, nil
}

type scriptedTextStream struct{}

func (*scriptedTextStream) Recv() (string, error) { return "", errors.New("done") }
func (*scriptedTextStream) Close() error          { return nil }

func findAction(t *testing.T, actions []Action, id string) Action {
	t.Helper()
	for _, action := range actions {
		if action.ID == id {
			return action
		}
	}
	t.Fatalf("action %q not found", id)
	return Action{}
}

func TestVMActionAvailabilityAndRequests(t *testing.T) {
	backend := &resourceBackend{machines: []Machine{{Name: "off", State: "stopped"}, {Name: "run", State: "running", Default: true}, {Name: "system", State: "running", System: true}}, machine: map[string]Machine{"run": {Name: "run", State: "running", Distro: "ubuntu"}}}
	resource := newDashboardVMResource(backend)
	resource.showSystem = true
	rows, err := resource.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !backend.machineList.IncludeSystem {
		t.Fatal("VM list did not request system metadata")
	}
	byID := map[string]Row{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	cases := []struct {
		action, row string
		enabled     bool
	}{
		{"vm.start", "off", true}, {"vm.start", "run", false},
		{"vm.stop", "run", true}, {"vm.stop", "off", false},
		{"vm.restart", "run", true}, {"vm.restart", "system", false},
		{"vm.delete", "system", false}, {"vm.default", "run", false},
		{"vm.shell", "off", false}, {"vm.shell", "run", true},
	}
	for _, test := range cases {
		action := findAction(t, resource.Actions(), test.action)
		if got := action.Available(byID[test.row]).Enabled; got != test.enabled {
			t.Errorf("%s on %s enabled=%t, want %t", test.action, test.row, got, test.enabled)
		}
	}
	if danger := findAction(t, resource.Actions(), "vm.delete").Danger; danger != DangerTypedTarget {
		t.Fatalf("delete danger = %v", danger)
	}
	if _, err := findAction(t, resource.Actions(), "vm.start").Execute(context.Background(), byID["off"], nil); err != nil || backend.started != "off" {
		t.Fatalf("start mapping = %q, %v", backend.started, err)
	}
	if _, err := findAction(t, resource.Actions(), "vm.stop").Execute(context.Background(), byID["run"], nil); err != nil || backend.stop.Name != "run" {
		t.Fatalf("stop mapping = %#v, %v", backend.stop, err)
	}
	if _, err := findAction(t, resource.Actions(), "vm.restart").Execute(context.Background(), byID["run"], nil); err != nil || backend.restarted != "run" {
		t.Fatalf("restart mapping = %q, %v", backend.restarted, err)
	}
	if _, err := findAction(t, resource.Actions(), "vm.delete").Execute(context.Background(), byID["off"], nil); err != nil || backend.deleted.Name != "off" {
		t.Fatalf("delete mapping = %#v, %v", backend.deleted, err)
	}
	if _, err := findAction(t, resource.Actions(), "vm.default").Execute(context.Background(), byID["off"], nil); err != nil || backend.defaultM != "off" {
		t.Fatalf("default mapping = %q, %v", backend.defaultM, err)
	}
	if detail, err := resource.Describe(context.Background(), byID["run"]); err != nil || backend.gotMachine != "run" || !strings.Contains(detail, "distro: ubuntu") {
		t.Fatalf("describe mapping detail=%q machine=%q err=%v", detail, backend.gotMachine, err)
	}
}

func TestVMFormsAndLogTransferRequests(t *testing.T) {
	backend := &resourceBackend{}
	resource := newDashboardVMResource(backend)
	create := resource.GlobalActions()[0]
	if _, err := create.Execute(context.Background(), Row{}, Values{"distro": "ubuntu", "name": "dev", "cpus": "4", "memory": "8192", "disk": "40", "network": "shared", "share-users": "true", "isolated": "false"}); err != nil {
		t.Fatal(err)
	}
	wantCreate := CreateMachineRequest{Name: "dev", Distro: "ubuntu", CPUs: 4, MemoryMiB: 8192, DiskGiB: 40, Network: "shared", ShareUsers: true}
	if !reflect.DeepEqual(backend.create, wantCreate) {
		t.Fatalf("create request = %#v, want %#v", backend.create, wantCreate)
	}
	if _, err := createMachineRequest(Values{"distro": "ubuntu", "cpus": "zero"}); err == nil {
		t.Fatal("invalid CPU value accepted")
	}
	row := Row{ID: "dev", State: "running"}
	if _, err := findAction(t, resource.Actions(), "vm.clone").Execute(context.Background(), row, Values{"name": "copy"}); err != nil || backend.clone != (CloneMachineRequest{Source: "dev", Name: "copy"}) {
		t.Fatalf("clone = %#v, %v", backend.clone, err)
	}
	if _, err := findAction(t, resource.Actions(), "vm.rename").Execute(context.Background(), row, Values{"name": "renamed"}); err != nil || backend.rename != (RenameMachineRequest{Name: "dev", NewName: "renamed"}) {
		t.Fatalf("rename = %#v, %v", backend.rename, err)
	}
	if _, err := findAction(t, resource.Actions(), "vm.logs").Execute(context.Background(), row, Values{"source": "previous-console", "follow": "true"}); err != nil {
		t.Fatal(err)
	}
	if got, want := backend.log, (MachineLogRequest{Machine: "dev", Source: MachineLogPreviousConsole, Follow: true}); got != want {
		t.Fatalf("log request = %#v, want %#v", got, want)
	}
	upload := findAction(t, resource.Actions(), "vm.upload")
	if _, err := upload.Execute(context.Background(), row, Values{"local": "/tmp/input", "guest": "relative"}); err == nil {
		t.Fatal("relative guest path accepted")
	}
	if _, err := upload.Execute(context.Background(), row, Values{"local": "/tmp/input", "guest": "/root/input"}); err != nil {
		t.Fatal(err)
	}
	if !backend.uploaded || backend.transfer != (TransferRequest{Machine: "dev", LocalPath: "/tmp/input", GuestPath: "/root/input"}) {
		t.Fatalf("upload request = %#v", backend.transfer)
	}
	if _, err := findAction(t, resource.Actions(), "vm.download").Execute(context.Background(), row, Values{"local": "/tmp/output", "guest": "/root/output"}); err != nil || !backend.download {
		t.Fatalf("download mapping error=%v request=%#v", err, backend.transfer)
	}
}
