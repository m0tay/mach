package tui

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/m0tay/mach/internal/distro"
)

type vmResource struct {
	b          Backend
	showSystem bool
	engines    []Engine
	system     map[string]bool
}

func newVMResource(b Backend) *vmResource { return &vmResource{b: b, system: make(map[string]bool)} }

func (r *vmResource) Name() string      { return "vm" }
func (r *vmResource) Aliases() []string { return []string{"vms"} }
func (r *vmResource) Columns() []Column {
	return []Column{{"NAME", 16, 0}, {"STATE", 9, 0}, {"DISTRO", 10, 0}, {"CPUS", 4, 1}, {"MEMORY", 12, 2}, {"IP", 15, 3}}
}
func (r *vmResource) List(ctx context.Context) ([]Row, error) {
	vms, engines, err := r.b.List(ctx)
	if err != nil {
		return nil, err
	}
	r.engines = engines
	rows := make([]Row, 0, len(vms))
	for _, vm := range vms {
		r.system[vm.Name] = vm.System
		if vm.System && !r.showSystem {
			continue
		}
		rows = append(rows, Row{ID: vm.Name, State: vm.State, Cells: []string{vm.Name, vm.State, vm.Distro, fmt.Sprint(vm.CPUs), fmt.Sprintf("%d MiB", vm.MemoryMiB), vm.IP}})
	}
	return rows, nil
}
func (r *vmResource) isSystem(name string) bool { return r.system[name] }
func (r *vmResource) Actions() []Action {
	return []Action{
		{Key: "s", Label: "start", Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Start(ctx, row.ID) }},
		{Key: "x", Label: "stop", Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Stop(ctx, row.ID) }},
		{Key: "r", Label: "restart", Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Restart(ctx, row.ID) }},
		{Key: "D", Label: "delete", Confirm: true, Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Delete(ctx, row.ID) }},
		{Key: "l", Label: "logs", Run: func(ctx context.Context, row Row) (string, error) { return r.b.Logs(ctx, row.ID) }},
		{Key: "enter", Label: "shell", Interactive: func(row Row) *exec.Cmd { return r.b.ShellCommand(row.ID) }},
		{Key: "o", Label: "shell", Interactive: func(row Row) *exec.Cmd { return r.b.ShellCommand(row.ID) }},
	}
}
func (r *vmResource) Describe(ctx context.Context, row Row) (string, error) {
	vms, _, err := r.b.List(ctx)
	if err != nil {
		return "", err
	}
	for _, vm := range vms {
		if vm.Name == row.ID {
			return fmt.Sprintf("name: %s\ndistro: %s\nstate: %s\nip: %s\ncpus: %d\nmemory: %d MiB\ndisk: %d GiB\ndefault: %t\nsystem: %t", vm.Name, vm.Distro, vm.State, vm.IP, vm.CPUs, vm.MemoryMiB, vm.DiskGiB, vm.Default, vm.System), nil
		}
	}
	return "", fmt.Errorf("VM %q not found", row.ID)
}

// dashboardVMResource is the controller-neutral VM view used by the pane
// dashboard. vmResource above remains only for the old root-model seam.
type dashboardVMResource struct {
	mu       sync.Mutex // List and Describe run on command goroutines
	b        DashboardBackend
	machines map[string]Machine
	notice   string
	// showSystem reveals Mach's protected infrastructure VM; it is hidden by
	// default because it is not one of the user's machines.
	showSystem bool
	defaults   CreateDefaults
}

func newDashboardVMResource(b DashboardBackend) *dashboardVMResource {
	return &dashboardVMResource{b: b, machines: make(map[string]Machine)}
}

func (*dashboardVMResource) Name() string      { return "vm" }
func (*dashboardVMResource) Aliases() []string { return []string{"vms", "machines"} }
func (*dashboardVMResource) Columns() []Column {
	return []Column{
		{Title: "NAME", Width: 20},
		{Title: "STATE", Width: 13},
		{Title: "DISTRO", Width: 10},
		{Title: "CPUS", Width: 5, Priority: 1},
		{Title: "MEMORY", Width: 10, Priority: 2},
		{Title: "IP", Width: 16, Priority: 3},
	}
}

func (r *dashboardVMResource) List(ctx context.Context) ([]Row, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	machines, err := r.b.ListMachines(ctx, MachineListRequest{IncludeSystem: true})
	if err != nil {
		return nil, err
	}
	r.machines = make(map[string]Machine, len(machines))
	rows := make([]Row, 0, len(machines))
	var systemRows []Row
	var notices []string
	hasDefault := false
	for _, machine := range machines {
		r.machines[machine.Name] = machine
		if machine.System {
			// Mach's own VM goes last, behind the user's.
			if r.showSystem {
				systemRows = append(systemRows, machineRow(machine))
			}
			continue
		}
		rows = append(rows, machineRow(machine))
		hasDefault = hasDefault || machine.Default
		if machine.Problem != "" {
			notices = append(notices, machine.Name+" is broken: "+machine.Problem)
		}
	}
	if checker, ok := r.b.(DefaultMachineChecker); ok && !hasDefault {
		if problem := checker.DefaultMachineProblem(ctx); problem != "" {
			notices = append([]string{problem}, notices...)
		}
	}
	r.notice = strings.Join(notices, "; ")
	if provider, ok := r.b.(CreateDefaultsProvider); ok {
		if defaults, err := provider.CreateDefaults(ctx); err == nil {
			r.defaults = defaults
		}
	}
	return append(rows, systemRows...), nil
}

// Notice reports a broken VM or an unresolvable default from the last List.
func (r *dashboardVMResource) Notice() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.notice
}

func machineRow(machine Machine) Row {
	name := machine.Name
	if machine.Default {
		name += " (default)"
	}
	if machine.System {
		name += " (Mach)"
	}
	return Row{
		ID:    machine.Name,
		State: machine.State,
		Muted: machine.System,
		Cells: []string{name, machine.State, machine.Distro, strconv.FormatUint(uint64(machine.CPUs), 10), fmt.Sprintf("%d MiB", machine.MemoryMiB), machine.IP},
	}
}

func (r *dashboardVMResource) Describe(ctx context.Context, row Row) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cached, ok := r.machines[row.ID]; ok && cached.Problem != "" {
		return "name: " + cached.Name + "\nstate: broken\nproblem: " + cached.Problem, nil
	}
	machine, err := r.b.GetMachine(ctx, row.ID)
	if err != nil {
		return "", err
	}
	r.machines[machine.Name] = machine
	return describeMachine(machine), nil
}

const systemNote = "Mach's own VM. It runs Docker and Kubernetes\nfor you and is managed by Mach, not by you.\n\n"

func describeMachine(machine Machine) string {
	text := describeMachineFields(machine)
	if machine.System {
		return systemNote + text
	}
	return text
}

func describeMachineFields(machine Machine) string {
	lines := []string{
		"name: " + machine.Name,
		"state: " + machine.State,
		"distro: " + machine.Distro,
		"architecture: " + machine.Architecture,
		"ip: " + machine.IP,
		fmt.Sprintf("cpus: %d", machine.CPUs),
		fmt.Sprintf("memory: %d MiB", machine.MemoryMiB),
		fmt.Sprintf("disk: %d GiB", machine.DiskGiB),
		fmt.Sprintf("default: %t", machine.Default),
		fmt.Sprintf("system: %t", machine.System),
		fmt.Sprintf("isolated: %t", machine.Isolated),
	}
	if machine.Network.Name != "" {
		lines = append(lines,
			"network: "+machine.Network.Name,
			"network address: "+machine.Network.Address,
			"network state: "+machine.Network.State,
		)
	}
	return strings.Join(lines, "\n")
}

func (r *dashboardVMResource) machine(row Row) Machine {
	r.mu.Lock()
	defer r.mu.Unlock()
	if machine, ok := r.machines[row.ID]; ok {
		return machine
	}
	return Machine{Name: row.ID, State: row.State}
}

// Actions are unavailable on a broken VM; it has no readable descriptor.
func (r *dashboardVMResource) Actions() []Action {
	actions := r.machineActions()
	for i := range actions {
		availability := actions[i].Availability
		actions[i].Availability = func(row Row) Availability {
			if problem := r.machine(row).Problem; problem != "" {
				return unavailable("VM is broken: " + problem)
			}
			if availability == nil {
				return available()
			}
			return availability(row)
		}
	}
	return actions
}

func (r *dashboardVMResource) machineActions() []Action {
	return []Action{
		{
			ID: "vm.start", Key: "s", Label: "start", Availability: func(row Row) Availability {
				if r.machine(row).System {
					return unavailable("system VMs are managed by Mach")
				}
				if !isStopped(row.State) {
					return unavailable("VM is not stopped")
				}
				return available()
			}, Execute: func(ctx context.Context, row Row, _ Values) (ActionResult, error) {
				_, err := r.b.StartMachine(ctx, row.ID)
				return ActionResult{Refresh: err == nil}, err
			},
		},
		{
			ID: "vm.stop", Key: "x", Label: "stop", Availability: func(row Row) Availability {
				if r.machine(row).System {
					return unavailable("system VMs are managed by Mach")
				}
				if !isRunning(row.State) {
					return unavailable("VM is not running")
				}
				return available()
			}, Execute: func(ctx context.Context, row Row, _ Values) (ActionResult, error) {
				_, err := r.b.StopMachine(ctx, StopMachineRequest{Name: row.ID})
				return ActionResult{Refresh: err == nil}, err
			},
		},
		{
			ID: "vm.restart", Key: "r", Label: "restart", Availability: func(row Row) Availability {
				if r.machine(row).System {
					return unavailable("system VMs are managed by Mach")
				}
				if !isRunning(row.State) {
					return unavailable("VM is not running")
				}
				return available()
			}, Execute: func(ctx context.Context, row Row, _ Values) (ActionResult, error) {
				_, err := r.b.RestartMachine(ctx, row.ID)
				return ActionResult{Refresh: err == nil}, err
			},
		},
		{
			ID: "vm.clone", Key: "c", Label: "clone", Fields: []Field{requiredTextField("name", "New name")}, Availability: func(row Row) Availability {
				if r.machine(row).System {
					return unavailable("system VMs cannot be cloned")
				}
				return available()
			}, Execute: func(ctx context.Context, row Row, values Values) (ActionResult, error) {
				name, err := requiredValue(values, "name")
				if err != nil {
					return ActionResult{}, err
				}
				_, err = r.b.CloneMachine(ctx, CloneMachineRequest{Source: row.ID, Name: name})
				return ActionResult{Refresh: err == nil}, err
			},
		},
		{
			ID: "vm.rename", Key: "e", Label: "rename", Fields: []Field{requiredTextField("name", "New name")}, Availability: func(row Row) Availability {
				if r.machine(row).System {
					return unavailable("system VMs cannot be renamed")
				}
				return available()
			}, Execute: func(ctx context.Context, row Row, values Values) (ActionResult, error) {
				name, err := requiredValue(values, "name")
				if err != nil {
					return ActionResult{}, err
				}
				_, err = r.b.RenameMachine(ctx, RenameMachineRequest{Name: row.ID, NewName: name})
				return ActionResult{Refresh: err == nil}, err
			},
		},
		{
			ID: "vm.delete", Key: "D", Label: "remove", Danger: DangerTypedTarget, Availability: func(row Row) Availability {
				if r.machine(row).System {
					return unavailable("system VMs cannot be deleted")
				}
				return available()
			}, Execute: func(ctx context.Context, row Row, _ Values) (ActionResult, error) {
				_, err := r.b.DeleteMachine(ctx, DeleteMachineRequest{Name: row.ID})
				return ActionResult{Refresh: err == nil}, err
			},
		},
		{
			ID: "vm.default", Key: "*", Label: "make default", Availability: func(row Row) Availability {
				machine := r.machine(row)
				if machine.System {
					return unavailable("system VMs cannot be the default")
				}
				if machine.Default {
					return unavailable("already the default VM")
				}
				return available()
			}, Execute: func(ctx context.Context, row Row, _ Values) (ActionResult, error) {
				_, err := r.b.SetDefaultMachine(ctx, row.ID)
				return ActionResult{Refresh: err == nil}, err
			},
		},
		{
			ID: "vm.shell", Key: "enter", Label: "shell", Primary: true, Availability: func(row Row) Availability {
				if !isRunning(row.State) {
					return unavailable("VM is not running")
				}
				return available()
			}, Execute: func(_ context.Context, row Row, _ Values) (ActionResult, error) {
				return ActionResult{Exec: r.b.ShellCommand(row.ID), Refresh: true}, nil
			},
		},
		{
			ID: "vm.logs", Key: "l", Label: "logs", Fields: logFields(), Execute: func(ctx context.Context, row Row, values Values) (ActionResult, error) {
				stream, err := r.b.MachineLogs(ctx, MachineLogRequest{Machine: row.ID, Source: MachineLogSource(values.String("source")), Follow: values.String("follow") == "true"})
				if err != nil {
					return ActionResult{}, err
				}
				return ActionResult{Stream: stream}, nil
			},
		},
		transferAction(r, "vm.upload", "u", "upload", true),
		transferAction(r, "vm.download", "d", "download", false),
	}
}

func (r *dashboardVMResource) GlobalActions() []Action {
	r.mu.Lock()
	defaults, showSystem := r.defaults, r.showSystem
	r.mu.Unlock()
	toggle := "show Mach VM"
	if showSystem {
		toggle = "hide Mach VM"
	}
	return []Action{{
		ID: "vm.create", Key: "n", Label: "create", Title: "New VM", Fields: createMachineFields(defaults),
		OperationLabel: func(_ Row, values Values) string {
			if name := strings.TrimSpace(values.String("name")); name != "" {
				return "creating " + name
			}
			return "creating " + values.String("distro") + " VM"
		},
		Execute: func(ctx context.Context, _ Row, values Values) (ActionResult, error) {
			request, err := createMachineRequest(values)
			if err != nil {
				return ActionResult{}, err
			}
			if creator, ok := r.b.(ProgressCreator); ok {
				_, err = creator.CreateMachineWithProgress(ctx, request, func(p CreateProgress) { reportProgress(ctx, p) })
			} else {
				_, err = r.b.CreateMachine(ctx, request)
			}
			return ActionResult{Refresh: err == nil}, err
		},
	}, {
		ID: "vm.system", Key: "S", Label: toggle,
		OperationLabel: func(Row, Values) string {
			if showSystem {
				return "hiding the Mach VM"
			}
			return "showing the Mach VM"
		},
		Execute: func(context.Context, Row, Values) (ActionResult, error) {
			r.mu.Lock()
			r.showSystem = !r.showSystem
			r.mu.Unlock()
			return ActionResult{Refresh: true, Quiet: true}, nil
		},
	}}
}

func (*dashboardVMResource) EmptyState() EmptyState {
	return EmptyState{Title: "No VMs yet", Detail: "Create a Linux VM to get started.", NextAction: "Press n to create your first VM"}
}

func (*dashboardVMResource) RefreshPolicy() RefreshPolicy {
	return RefreshPolicy{EventKinds: []string{"machine", "vm", "worker", "network"}}
}

func (r *dashboardVMResource) PrimaryAction(row Row) string {
	if isRunning(row.State) {
		return "vm.shell"
	}
	return ""
}

func available() Availability { return Availability{Enabled: true} }

func unavailable(reason string) Availability { return Availability{Reason: reason} }

func isRunning(state string) bool {
	return strings.EqualFold(state, "running")
}

func isStopped(state string) bool {
	return strings.EqualFold(state, "stopped") || strings.EqualFold(state, "off")
}

func requiredTextField(name, label string) Field {
	return Field{Name: name, Label: label, Kind: FieldText, Required: true, Validate: func(values Values) error {
		_, err := requiredValue(values, name)
		return err
	}}
}

func requiredValue(values Values, name string) (string, error) {
	value := strings.TrimSpace(values.String(name))
	if value == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return value, nil
}

// createMachineFields builds the create form. Resources are prefilled from the
// controller's defaults when known; the distro comes from the setup choice.
func createMachineFields(defaults CreateDefaults) []Field {
	chosen := distro.Default
	if _, ok := distro.Lookup(defaults.Distro); ok {
		chosen = defaults.Distro
	}
	options := make([]FieldOption, 0, len(distro.All()))
	for _, d := range distro.All() {
		option := FieldOption{Value: d.Name, Label: d.Title, Description: d.Description}
		if d.Status == distro.Experimental {
			option.Badge = "experimental"
		}
		options = append(options, option)
	}
	number := func(n uint64) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatUint(n, 10)
	}
	return []Field{
		{Name: "distro", Label: "Distro", Kind: FieldSelect, Default: chosen, Required: true, Options: options},
		{Name: "name", Label: "Name", Kind: FieldText, Placeholder: "chosen for you"},
		{Name: "cpus", Label: "CPUs", Kind: FieldText, Default: number(uint64(defaults.CPUs)), Placeholder: "default", Validate: positiveUintField("cpus", 32)},
		{Name: "memory", Label: "Memory (MiB)", Kind: FieldText, Default: number(defaults.MemoryMiB), Placeholder: "default", Validate: positiveUintField("memory", 64)},
		{Name: "disk", Label: "Disk (GiB)", Kind: FieldText, Default: number(defaults.DiskGiB), Placeholder: "default", Validate: positiveUintField("disk", 64)},
		{Name: "share-users", Label: "Share /Users", Kind: FieldBoolean, Default: "false", Help: "Guest commands can read your host files."},
		{Name: "network", Label: "Network", Kind: FieldText, Placeholder: "NAT (default)", Help: "A named network from machctl network ls."},
		{Name: "isolated", Label: "Isolated", Kind: FieldBoolean, Default: "false", Help: "No network identity shared with the host."},
	}
}

func positiveUintField(name string, bits int) func(Values) error {
	return func(values Values) error {
		value := strings.TrimSpace(values.String(name))
		if value == "" {
			return nil
		}
		parsed, err := strconv.ParseUint(value, 10, bits)
		if err != nil || parsed == 0 {
			return fmt.Errorf("%s must be a positive number", name)
		}
		return nil
	}
}

func createMachineRequest(values Values) (CreateMachineRequest, error) {
	distro, err := requiredValue(values, "distro")
	if err != nil {
		return CreateMachineRequest{}, err
	}
	request := CreateMachineRequest{Name: strings.TrimSpace(values.String("name")), Distro: distro, Network: strings.TrimSpace(values.String("network")), ShareUsers: values.String("share-users") == "true", Isolated: values.String("isolated") == "true"}
	if request.CPUs, err = optionalUint32(values, "cpus"); err != nil {
		return CreateMachineRequest{}, err
	}
	if request.MemoryMiB, err = optionalUint64(values, "memory"); err != nil {
		return CreateMachineRequest{}, err
	}
	if request.DiskGiB, err = optionalUint64(values, "disk"); err != nil {
		return CreateMachineRequest{}, err
	}
	return request, nil
}

func optionalUint32(values Values, name string) (uint32, error) {
	value := strings.TrimSpace(values.String(name))
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseUint(value, 10, 32)
	if err != nil || parsed == 0 {
		return 0, fmt.Errorf("%s must be a positive number", name)
	}
	return uint32(parsed), nil
}

func optionalUint64(values Values, name string) (uint64, error) {
	value := strings.TrimSpace(values.String(name))
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil || parsed == 0 {
		return 0, fmt.Errorf("%s must be a positive number", name)
	}
	return parsed, nil
}

func logFields() []Field {
	return []Field{
		{Name: "source", Label: "Source", Kind: FieldSelect, Default: string(MachineLogWorker), Required: true, Options: []FieldOption{{Value: string(MachineLogWorker), Label: "Worker"}, {Value: string(MachineLogConsole), Label: "Current console"}, {Value: string(MachineLogPreviousConsole), Label: "Previous console"}}, Validate: func(values Values) error {
			switch MachineLogSource(values.String("source")) {
			case MachineLogWorker, MachineLogConsole, MachineLogPreviousConsole:
				return nil
			default:
				return fmt.Errorf("select a log source")
			}
		}},
		{Name: "follow", Label: "Follow", Kind: FieldBoolean, Default: "false"},
	}
}

func transferAction(r *dashboardVMResource, id, key, label string, upload bool) Action {
	fields := []Field{
		{Name: "local", Label: "Host path", Kind: FieldText, Required: true, Validate: func(values Values) error { _, err := requiredValue(values, "local"); return err }},
		{Name: "guest", Label: "Guest path", Kind: FieldText, Required: true, Validate: absoluteGuestPath},
	}
	if !upload {
		fields = append(fields, Field{Name: "overwrite", Label: "Overwrite existing host file", Kind: FieldBoolean, Default: "false"})
	}
	return Action{
		ID: id, Key: key, Label: label, Fields: fields,
		Danger: func() Danger {
			if upload {
				return DangerNone
			}
			return DangerConfirm
		}(),
		Availability: func(row Row) Availability {
			if upload && r.machine(row).System {
				return unavailable("system VMs are managed by Mach")
			}
			if !isRunning(row.State) {
				return unavailable("VM is not running")
			}
			return available()
		},
		Execute: func(ctx context.Context, row Row, values Values) (ActionResult, error) {
			local, err := requiredValue(values, "local")
			if err != nil {
				return ActionResult{}, err
			}
			if err := absoluteGuestPath(values); err != nil {
				return ActionResult{}, err
			}
			request := TransferRequest{Machine: row.ID, LocalPath: local, GuestPath: values.String("guest"), Overwrite: values.String("overwrite") == "true"}
			if upload {
				_, err = r.b.Upload(ctx, request)
			} else {
				_, err = r.b.Download(ctx, request)
			}
			return ActionResult{Refresh: err == nil}, err
		},
	}
}

func absoluteGuestPath(values Values) error {
	guest, err := requiredValue(values, "guest")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(guest, "/") {
		return fmt.Errorf("guest path must be absolute")
	}
	return nil
}
