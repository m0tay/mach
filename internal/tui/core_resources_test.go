package tui

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCoreResourcesOrder(t *testing.T) {
	resources := CoreResources(&resourceBackend{})
	want := []string{"vm", "network", "engine", "dns", "system", "doctor", "events"}
	if len(resources) != len(want) {
		t.Fatalf("resources = %d, want %d", len(resources), len(want))
	}
	for index, name := range want {
		if got := resources[index].Name(); got != name {
			t.Errorf("resource %d = %q, want %q", index, got, name)
		}
	}
}

func TestNetworkResourceUsesDefinitionsHelperAndAttachments(t *testing.T) {
	backend := &resourceBackend{
		networks: NetworkList{Helper: HelperStatus{Available: false, Message: "helper not installed"}, Networks: []Network{{Name: "shared", Mode: "shared", CIDR: "192.0.2.0/24", Gateway: "192.0.2.1", Healthy: true, Machines: []Machine{{Name: "dev", State: "running", Network: NetworkAttachment{Address: "192.0.2.4"}}}}}},
		network:  map[string]Network{"shared": {Name: "shared", Mode: "shared", CIDR: "192.0.2.0/24", Healthy: true, Machines: []Machine{{Name: "dev", State: "running", Network: NetworkAttachment{Address: "192.0.2.4"}}}}},
	}
	resource := newNetworkResource(backend)
	rows, err := resource.List(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Cells[4] != "1" {
		t.Fatalf("network rows = %#v, %v", rows, err)
	}
	detail, err := resource.Describe(context.Background(), rows[0])
	if err != nil || !strings.Contains(detail, "helper: unavailable — helper not installed") || !strings.Contains(detail, "dev (running, 192.0.2.4)") {
		t.Fatalf("network detail = %q, %v", detail, err)
	}
	if got := resource.EmptyState().Title; got != "No named networks" {
		t.Fatalf("empty title = %q", got)
	}
}

func TestEngineActionsKeepK3sReadOnlyAndLogsAvailable(t *testing.T) {
	backend := &resourceBackend{engines: []Engine{{Name: "docker", State: "running"}, {Name: "k3s", State: "running"}}}
	resource := newEngineResource(backend)
	rows, err := resource.List(context.Background())
	if err != nil || len(rows) != 2 {
		t.Fatalf("engine rows = %#v, %v", rows, err)
	}
	if got := findAction(t, resource.Actions(), "engine.stop").Available(rows[1]); got.Enabled || got.Reason != "K3s is managed with Docker" {
		t.Fatalf("K3s lifecycle availability = %#v", got)
	}
	if _, err := findAction(t, resource.Actions(), "engine.start").Execute(context.Background(), rows[0], nil); err != nil || backend.engineOp.name != "docker" || backend.engineOp.state != "running" {
		t.Fatalf("start mapping = %#v, %v", backend.engineOp, err)
	}
	result, err := findAction(t, resource.Actions(), "engine.logs").Execute(context.Background(), rows[1], Values{"lines": "42"})
	if err != nil || result.Text != "journal" || backend.engineLog.name != "k3s" || backend.engineLog.lines != 42 {
		t.Fatalf("K3s logs = %#v %#v %v", result, backend.engineLog, err)
	}
}

func TestDNSDoctorAndSystemResources(t *testing.T) {
	started := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	backend := &resourceBackend{
		dns:    DNSStatus{Enabled: true, Reachable: false, Address: "127.0.0.1", Resolver: "scutil"},
		system: SystemStatus{Version: "0.22.0", State: "ready", SocketPath: "/tmp/machd.sock", StartedAt: started, ManagedVMCreation: true},
		doctor: DoctorReport{MinimumCPUs: 2, Checks: []DoctorCheck{{Name: "virtualization", State: "pass", Detail: "available"}, {Name: "disk", State: "warn", Detail: "low space"}, {Name: "network", State: "fail", Detail: "offline"}}},
	}
	dns := newDNSResource(backend)
	rows, err := dns.List(context.Background())
	if err != nil || rows[0].State != "enabled" || rows[1].State != "unreachable" || rows[2].Cells[2] != "scutil" {
		t.Fatalf("DNS rows = %#v, %v", rows, err)
	}
	if _, err := dns.Actions()[0].Execute(context.Background(), rows[0], nil); err != nil || backend.dnsSet == nil || *backend.dnsSet {
		t.Fatalf("DNS toggle = %v, %v", backend.dnsSet, err)
	}
	system := newSystemResource(backend)
	if rows, err := system.List(context.Background()); err != nil || rows[3].Cells[1] != "2026-12-08T12:00:00Z" {
		t.Fatalf("system rows = %#v, %v", rows, err)
	}
	doctor := newDoctorResource(backend)
	if rows, err := doctor.List(context.Background()); err != nil || len(rows) != 3 || rows[0].State != "pass" || rows[1].State != "warn" || rows[2].State != "fail" {
		t.Fatalf("doctor rows = %#v, %v", rows, err)
	}
	detail, err := doctor.Describe(context.Background(), Row{})
	if err != nil || !strings.Contains(detail, "network: fail — offline") {
		t.Fatalf("doctor detail = %q, %v", detail, err)
	}
}

func TestEventResourceOrdersDeduplicatesAndFilters(t *testing.T) {
	resource := newEventResource()
	resource.SetEvents([]Event{
		{Sequence: 2, OccurredAt: time.Date(2026, 1, 1, 0, 0, 2, 0, time.UTC), Kind: "worker.ready", Resource: "dev", Message: "ready"},
		{Sequence: 1, OccurredAt: time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC), Kind: "network.changed", Resource: "shared", Message: "attached"},
		{Sequence: 2, OccurredAt: time.Date(2026, 1, 1, 0, 0, 3, 0, time.UTC), Kind: "worker.ready", Resource: "dev", Message: "replacement"},
	})
	rows, err := resource.List(context.Background())
	if err != nil || len(rows) != 2 || rows[0].ID != "1" || rows[1].ID != "2" || rows[1].Cells[3] != "ready" {
		t.Fatalf("events = %#v, %v", rows, err)
	}
	resource.SetFilter("shared")
	rows, err = resource.List(context.Background())
	if err != nil || len(rows) != 1 || rows[0].ID != "1" {
		t.Fatalf("filtered events = %#v, %v", rows, err)
	}
	if !resource.Follow() {
		t.Fatal("events should follow by default")
	}
	if _, err := findAction(t, resource.Actions(), "events.follow").Execute(context.Background(), Row{}, nil); err != nil || resource.Follow() {
		t.Fatalf("toggle follow err=%v follow=%t", err, resource.Follow())
	}
}
