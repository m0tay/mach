package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// CoreResources returns the controller-owned views. Workload views are
// deliberately supplied by cmd/mach because their clients are not controller
// resources.
func CoreResources(b DashboardBackend) []Resource {
	return []Resource{
		newDashboardVMResource(b),
		newNetworkResource(b),
		newEngineResource(b),
		newDNSResource(b),
		newSystemResource(b),
		newDoctorResource(b),
		newEventResource(),
	}
}

type dashboardNetworkResource struct {
	mu      sync.Mutex // List and Describe run on command goroutines
	b       DashboardBackend
	helper  HelperStatus
	network map[string]Network
}

func newNetworkResource(b DashboardBackend) *dashboardNetworkResource {
	return &dashboardNetworkResource{b: b, network: make(map[string]Network)}
}

func (*dashboardNetworkResource) Name() string      { return "network" }
func (*dashboardNetworkResource) Aliases() []string { return []string{"networks", "net"} }
func (*dashboardNetworkResource) Columns() []Column {
	return []Column{{Title: "NAME", Width: 18}, {Title: "MODE", Width: 10}, {Title: "CIDR", Width: 18}, {Title: "GATEWAY", Width: 16, Priority: 1}, {Title: "ATTACHED", Width: 9, Priority: 2}}
}

func (r *dashboardNetworkResource) List(ctx context.Context) ([]Row, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.b.ListNetworks(ctx)
	if err != nil {
		return nil, err
	}
	r.helper = list.Helper
	r.network = make(map[string]Network, len(list.Networks))
	rows := make([]Row, 0, len(list.Networks))
	for _, network := range list.Networks {
		r.network[network.Name] = network
		state := "healthy"
		if !network.Healthy {
			state = "unhealthy"
		}
		rows = append(rows, Row{ID: network.Name, State: state, Cells: []string{network.Name, network.Mode, network.CIDR, network.Gateway, fmt.Sprint(len(network.Machines))}})
	}
	return rows, nil
}

func (r *dashboardNetworkResource) Describe(ctx context.Context, row Row) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	network, err := r.b.GetNetwork(ctx, row.ID)
	if err != nil {
		return "", err
	}
	r.network[network.Name] = network
	lines := []string{
		"name: " + network.Name,
		"mode: " + network.Mode,
		"identity: " + network.Identity,
		"cidr: " + network.CIDR,
		"gateway: " + network.Gateway,
		"dhcp: " + network.DHCPStart + " - " + network.DHCPEnd,
		"pool: " + network.PoolStart + " - " + network.PoolEnd,
		fmt.Sprintf("mtu: %d", network.MTU),
		"bridge: " + network.BridgeInterface,
		"network: " + healthWord(network.Healthy),
		"helper: " + helperDescription(r.helper),
	}
	if len(network.Machines) == 0 {
		return strings.Join(append(lines, "attached machines: none"), "\n"), nil
	}
	lines = append(lines, "attached machines:")
	for _, machine := range network.Machines {
		lines = append(lines, fmt.Sprintf("- %s (%s, %s)", machine.Name, machine.State, machine.Network.Address))
	}
	return strings.Join(lines, "\n"), nil
}

func (*dashboardNetworkResource) Actions() []Action { return nil }
func (*dashboardNetworkResource) EmptyState() EmptyState {
	return EmptyState{Title: "No named networks", Detail: "VMs still use NAT.", NextAction: "Create one with machctl network create"}
}
func (*dashboardNetworkResource) RefreshPolicy() RefreshPolicy {
	return RefreshPolicy{EventKinds: []string{"network", "machine", "worker"}}
}

func helperDescription(helper HelperStatus) string {
	if !helper.Available {
		if helper.Message != "" {
			return "unavailable — " + helper.Message
		}
		return "unavailable"
	}
	detail := "healthy"
	if helper.Version != "" {
		detail += " (" + helper.Version + ")"
	}
	return detail
}

func healthWord(healthy bool) string {
	if healthy {
		return "healthy"
	}
	return "unhealthy"
}

type dashboardEngineResource struct {
	mu      sync.Mutex // List and Describe run on command goroutines
	b       DashboardBackend
	engines map[string]Engine
}

func newEngineResource(b DashboardBackend) *dashboardEngineResource {
	return &dashboardEngineResource{b: b, engines: make(map[string]Engine)}
}

func (*dashboardEngineResource) Name() string      { return "engine" }
func (*dashboardEngineResource) Aliases() []string { return []string{"engines"} }
func (*dashboardEngineResource) Columns() []Column {
	return []Column{{Title: "NAME", Width: 14}, {Title: "STATE", Width: 14}, {Title: "VERSION", Width: 16, Priority: 1}, {Title: "DETAIL", Width: 36, Priority: 2}}
}

func (r *dashboardEngineResource) List(ctx context.Context) ([]Row, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	engines, err := r.b.ListEngines(ctx)
	if err != nil {
		return nil, err
	}
	r.engines = make(map[string]Engine, len(engines))
	rows := make([]Row, 0, len(engines))
	for _, engine := range engines {
		r.engines[engine.Name] = engine
		rows = append(rows, Row{ID: engine.Name, State: engine.State, Cells: []string{engine.Name, engine.State, engine.Version, engine.Detail}})
	}
	return rows, nil
}

func (r *dashboardEngineResource) Describe(ctx context.Context, row Row) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	engine, err := r.b.GetEngine(ctx, row.ID)
	if err != nil {
		return "", err
	}
	r.engines[engine.Name] = engine
	lines := []string{
		"name: " + engine.Name,
		"state: " + engine.State,
		"version: " + engine.Version,
		"detail: " + engine.Detail,
		fmt.Sprintf("primary: %t", engine.Primary),
		fmt.Sprintf("compatible: %t", engine.Compatible),
	}
	if len(engine.Clusters) > 0 {
		lines = append(lines, "clusters:")
		for _, cluster := range engine.Clusters {
			lines = append(lines, fmt.Sprintf("- %s (%s)", cluster.ID, cluster.State))
		}
	}
	return strings.Join(lines, "\n"), nil
}

func (r *dashboardEngineResource) Actions() []Action {
	return []Action{
		engineAction(r, "engine.start", "s", "start Docker", "running", DangerNone),
		engineAction(r, "engine.stop", "x", "stop Docker", "stopped", DangerConfirm),
		engineAction(r, "engine.restart", "r", "restart Docker", "restarted", DangerNone),
		{
			ID: "engine.logs", Key: "l", Label: "logs", Fields: []Field{{Name: "lines", Label: "Lines", Kind: FieldText, Default: "200", Validate: positiveUintField("lines", 32)}},
			Availability: func(row Row) Availability {
				if row.ID != "docker" && row.ID != "k3s" {
					return unavailable("logs are available for Docker and K3s")
				}
				return available()
			},
			Execute: func(ctx context.Context, row Row, values Values) (ActionResult, error) {
				lines, err := optionalUint32(values, "lines")
				if err != nil {
					return ActionResult{}, err
				}
				if lines == 0 {
					lines = 200
				}
				text, err := r.b.EngineLogs(ctx, row.ID, lines)
				if err != nil {
					return ActionResult{}, err
				}
				return ActionResult{Text: text}, nil
			},
		},
	}
}

func engineAction(r *dashboardEngineResource, id, key, label, desired string, danger Danger) Action {
	return Action{
		ID: id, Key: key, Label: label, Danger: danger,
		Availability: func(row Row) Availability {
			if row.ID == "k3s" {
				return unavailable("K3s is managed with Docker")
			}
			if row.ID != "docker" {
				return unavailable("lifecycle is available for Docker only")
			}
			return available()
		},
		Execute: func(ctx context.Context, row Row, _ Values) (ActionResult, error) {
			_, err := r.b.SetEngineState(ctx, row.ID, desired)
			return ActionResult{Refresh: err == nil}, err
		},
	}
}

func (*dashboardEngineResource) EmptyState() EmptyState {
	return EmptyState{Title: "No engine configured", Detail: "Docker and K3s are managed by the system engine.", NextAction: "machctl docker start"}
}
func (*dashboardEngineResource) RefreshPolicy() RefreshPolicy {
	return RefreshPolicy{EventKinds: []string{"engine", "docker", "k3s", "worker"}}
}

type dashboardDNSResource struct {
	mu     sync.Mutex // List and Describe run on command goroutines
	b      DashboardBackend
	status DNSStatus
}

func newDNSResource(b DashboardBackend) *dashboardDNSResource { return &dashboardDNSResource{b: b} }

func (*dashboardDNSResource) Name() string      { return "dns" }
func (*dashboardDNSResource) Aliases() []string { return nil }
func (*dashboardDNSResource) Columns() []Column {
	return []Column{{Title: "CHECK", Width: 16}, {Title: "STATE", Width: 14}, {Title: "DETAIL", Width: 46, Priority: 1}}
}

func (r *dashboardDNSResource) List(ctx context.Context) ([]Row, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, err := r.b.DNSStatus(ctx)
	if err != nil {
		return nil, err
	}
	r.status = status
	return dnsRows(status), nil
}

func dnsRows(status DNSStatus) []Row {
	enabled := "disabled"
	if status.Enabled {
		enabled = "enabled"
	}
	reachable := "unreachable"
	if status.Reachable {
		reachable = "reachable"
	}
	return []Row{
		{ID: "configured", State: enabled, Cells: []string{"configured", enabled, status.Address}},
		{ID: "reachability", State: reachable, Cells: []string{"reachability", reachable, status.Address}},
		{ID: "resolver", State: "ready", Cells: []string{"resolver", "configured", status.Resolver}},
	}
}

func (r *dashboardDNSResource) Describe(ctx context.Context, _ Row) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, err := r.b.DNSStatus(ctx)
	if err != nil {
		return "", err
	}
	r.status = status
	return fmt.Sprintf("enabled: %t\nreachable: %t\naddress: %s\nresolver: %s", status.Enabled, status.Reachable, status.Address, status.Resolver), nil
}

func (r *dashboardDNSResource) Actions() []Action {
	return []Action{{
		ID: "dns.toggle", Key: "t", Label: "enable/disable DNS", Danger: DangerConfirm,
		Execute: func(ctx context.Context, _ Row, _ Values) (ActionResult, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			status, err := r.b.DNSStatus(ctx)
			if err != nil {
				return ActionResult{}, err
			}
			r.status, err = r.b.SetDNSEnabled(ctx, !status.Enabled)
			return ActionResult{Refresh: err == nil}, err
		},
	}}
}
func (*dashboardDNSResource) RefreshPolicy() RefreshPolicy {
	return RefreshPolicy{EventKinds: []string{"dns", "system"}}
}

type dashboardSystemResource struct {
	mu     sync.Mutex // List and Describe run on command goroutines
	b      DashboardBackend
	status SystemStatus
}

func newSystemResource(b DashboardBackend) *dashboardSystemResource {
	return &dashboardSystemResource{b: b}
}

func (*dashboardSystemResource) Name() string      { return "system" }
func (*dashboardSystemResource) Aliases() []string { return []string{"status"} }
func (*dashboardSystemResource) Columns() []Column {
	return []Column{{Title: "KEY", Width: 22}, {Title: "VALUE", Width: 58}}
}

func (r *dashboardSystemResource) List(ctx context.Context) ([]Row, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, err := r.b.SystemStatus(ctx)
	if err != nil {
		return nil, err
	}
	r.status = status
	return systemRows(status), nil
}

func systemRows(status SystemStatus) []Row {
	started := ""
	if !status.StartedAt.IsZero() {
		started = status.StartedAt.UTC().Format(time.RFC3339)
	}
	return []Row{
		{ID: "version", Cells: []string{"version", status.Version}},
		{ID: "state", State: status.State, Cells: []string{"state", status.State}},
		{ID: "socket", Cells: []string{"socket", status.SocketPath}},
		{ID: "started", Cells: []string{"started", started}},
		{ID: "managed-vm-creation", Cells: []string{"managed VM creation", fmt.Sprint(status.ManagedVMCreation)}},
	}
}

func (r *dashboardSystemResource) Describe(ctx context.Context, _ Row) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, err := r.b.SystemStatus(ctx)
	if err != nil {
		return "", err
	}
	r.status = status
	return strings.Join([]string{
		"version: " + status.Version,
		"state: " + status.State,
		"socket: " + status.SocketPath,
		"started: " + status.StartedAt.UTC().Format(time.RFC3339),
		fmt.Sprintf("managed VM creation: %t", status.ManagedVMCreation),
	}, "\n"), nil
}

func (r *dashboardSystemResource) Actions() []Action { return r.GlobalActions() }
func (r *dashboardSystemResource) GlobalActions() []Action {
	return []Action{
		{ID: "system.doctor", Key: "d", Label: "run doctor", Execute: func(ctx context.Context, _ Row, _ Values) (ActionResult, error) {
			report, err := r.b.Doctor(ctx)
			if err != nil {
				return ActionResult{}, err
			}
			return ActionResult{Text: describeDoctor(report)}, nil
		}},
		{ID: "system.events", Key: "l", Label: "open events", Execute: func(context.Context, Row, Values) (ActionResult, error) {
			return ActionResult{Text: "Open Events with :events."}, nil
		}},
	}
}
func (*dashboardSystemResource) RefreshPolicy() RefreshPolicy {
	return RefreshPolicy{EventKinds: []string{"system", "engine", "worker"}}
}

type dashboardDoctorResource struct {
	b DashboardBackend
}

func newDoctorResource(b DashboardBackend) *dashboardDoctorResource {
	return &dashboardDoctorResource{b: b}
}

func (*dashboardDoctorResource) Name() string      { return "doctor" }
func (*dashboardDoctorResource) Aliases() []string { return nil }
func (*dashboardDoctorResource) Columns() []Column {
	return []Column{{Title: "CHECK", Width: 24}, {Title: "STATE", Width: 12}, {Title: "DETAIL", Width: 48, Priority: 1}}
}

func (r *dashboardDoctorResource) List(ctx context.Context) ([]Row, error) {
	report, err := r.b.Doctor(ctx)
	if err != nil {
		return nil, err
	}
	return doctorRows(report), nil
}

func doctorRows(report DoctorReport) []Row {
	rows := make([]Row, 0, len(report.Checks))
	for _, check := range report.Checks {
		rows = append(rows, Row{ID: check.Name, State: check.State, Cells: []string{check.Name, check.State, check.Detail}})
	}
	return rows
}

func (r *dashboardDoctorResource) Describe(ctx context.Context, _ Row) (string, error) {
	report, err := r.b.Doctor(ctx)
	if err != nil {
		return "", err
	}
	return describeDoctor(report), nil
}

func describeDoctor(report DoctorReport) string {
	lines := []string{
		fmt.Sprintf("minimum CPUs: %d", report.MinimumCPUs),
		fmt.Sprintf("maximum CPUs: %d", report.MaximumCPUs),
		fmt.Sprintf("minimum memory: %d", report.MinimumMemoryBytes),
		fmt.Sprintf("maximum memory: %d", report.MaximumMemoryBytes),
	}
	for _, check := range report.Checks {
		lines = append(lines, fmt.Sprintf("%s: %s — %s", check.Name, check.State, check.Detail))
	}
	return strings.Join(lines, "\n")
}

func (r *dashboardDoctorResource) Actions() []Action { return r.GlobalActions() }
func (r *dashboardDoctorResource) GlobalActions() []Action {
	return []Action{{ID: "doctor.run", Key: "d", Label: "run doctor", Execute: func(ctx context.Context, _ Row, _ Values) (ActionResult, error) {
		report, err := r.b.Doctor(ctx)
		if err != nil {
			return ActionResult{}, err
		}
		return ActionResult{Text: describeDoctor(report)}, nil
	}}}
}
func (*dashboardDoctorResource) EmptyState() EmptyState {
	return EmptyState{Title: "No doctor checks", Detail: "Run doctor again to refresh host readiness.", NextAction: "d runs doctor"}
}
func (*dashboardDoctorResource) RefreshPolicy() RefreshPolicy {
	return RefreshPolicy{EventKinds: []string{"system", "engine", "network"}}
}

// dashboardEventResource is fed by the root event stream. It intentionally
// has no backend call: WatchEvents is a long-lived application concern.
type dashboardEventResource struct {
	mu      sync.Mutex // List and Describe run on command goroutines
	events  map[uint64]Event
	follow  bool
	filter  string
	cleared uint64 // events at or below this sequence were cleared locally
}

func newEventResource() *dashboardEventResource {
	return &dashboardEventResource{events: make(map[uint64]Event), follow: true}
}

func (*dashboardEventResource) Name() string      { return "events" }
func (*dashboardEventResource) Aliases() []string { return []string{"event"} }
func (*dashboardEventResource) Columns() []Column {
	return []Column{{Title: "TIME", Width: 20}, {Title: "KIND", Width: 20}, {Title: "RESOURCE", Width: 18, Priority: 1}, {Title: "MESSAGE", Width: 48, Priority: 2}}
}

func (r *dashboardEventResource) List(context.Context) ([]Row, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.orderedEvents()
	rows := make([]Row, 0, len(events))
	for _, event := range events {
		if r.filter != "" && !matchesEvent(event, r.filter) {
			continue
		}
		rows = append(rows, Row{ID: fmt.Sprintf("%d", event.Sequence), Cells: []string{event.OccurredAt.UTC().Format(time.RFC3339), event.Kind, event.Resource, event.Message}})
	}
	return rows, nil
}

func (r *dashboardEventResource) Describe(_ context.Context, row Row) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, event := range r.events {
		if fmt.Sprintf("%d", event.Sequence) == row.ID {
			return fmt.Sprintf("sequence: %d\ntime: %s\nkind: %s\nresource: %s\nmessage: %s", event.Sequence, event.OccurredAt.UTC().Format(time.RFC3339), event.Kind, event.Resource, event.Message), nil
		}
	}
	return "", fmt.Errorf("event %q not found", row.ID)
}

func (r *dashboardEventResource) Actions() []Action {
	return []Action{
		{ID: "events.follow", Key: "f", Label: "toggle follow", Execute: func(context.Context, Row, Values) (ActionResult, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.follow = !r.follow
			return ActionResult{}, nil
		}},
		{ID: "events.clear", Key: "c", Label: "clear local events", Danger: DangerConfirm, Execute: func(context.Context, Row, Values) (ActionResult, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			for sequence := range r.events {
				r.cleared = max(r.cleared, sequence)
			}
			r.events = make(map[uint64]Event)
			return ActionResult{}, nil
		}},
	}
}

func (r *dashboardEventResource) EmptyState() EmptyState {
	return EmptyState{Title: "No events yet", Detail: "Listening for controller events.", NextAction: "f toggles follow"}
}

// Append records an event exactly once, keyed by the controller's immutable
// sequence. The root trims its session history before passing it here.
func (r *dashboardEventResource) Append(event Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(event)
}

func (r *dashboardEventResource) add(event Event) {
	if event.Sequence == 0 || event.Sequence <= r.cleared {
		return
	}
	if _, exists := r.events[event.Sequence]; !exists {
		r.events[event.Sequence] = event
	}
}

func (r *dashboardEventResource) SetEvents(events []Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = make(map[uint64]Event, len(events))
	for _, event := range events {
		r.add(event)
	}
}

func (r *dashboardEventResource) orderedEvents() []Event {
	events := make([]Event, 0, len(r.events))
	for _, event := range r.events {
		events = append(events, event)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Sequence < events[j].Sequence })
	return events
}

func (r *dashboardEventResource) Follow() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.follow
}
func (r *dashboardEventResource) SetFilter(filter string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.filter = strings.TrimSpace(strings.ToLower(filter))
}
func (r *dashboardEventResource) Filter() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.filter
}

func matchesEvent(event Event, filter string) bool {
	haystack := strings.ToLower(strings.Join([]string{event.Kind, event.Resource, event.Message}, "\n"))
	return strings.Contains(haystack, filter)
}
