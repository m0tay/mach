package main

import (
	"testing"

	"github.com/m0tay/mach/internal/tui"
)

func TestDashboardBackendListsNetworksEnginesAndStatus(t *testing.T) {
	_, conn := startDashboardTestServer(t)
	backend := dashboardBackend{conn: conn}
	ctx := t.Context()
	networks, err := backend.ListNetworks(ctx)
	if err != nil || !networks.Helper.Available || len(networks.Networks) != 1 || len(networks.Networks[0].Machines) != 1 {
		t.Fatalf("ListNetworks() = %#v, %v", networks, err)
	}
	if _, err := backend.ListEngines(ctx); err != nil {
		t.Fatalf("ListEngines() error = %v", err)
	}
	if _, err := backend.SystemStatus(ctx); err != nil {
		t.Fatalf("SystemStatus() error = %v", err)
	}
}

// Every RPC surfaces a controller failure instead of returning zero data.
func TestDashboardBackendReportsControllerErrors(t *testing.T) {
	_, conn := startDashboardTestServer(t)
	_ = conn.Close()
	b := dashboardBackend{conn: conn}
	ctx := t.Context()
	transfer := tui.TransferRequest{Machine: "dev", LocalPath: t.TempDir(), GuestPath: "/tmp/x"}
	calls := map[string]func() error{
		"ListMachines":  func() error { _, err := b.ListMachines(ctx, tui.MachineListRequest{}); return err },
		"GetMachine":    func() error { _, err := b.GetMachine(ctx, "dev"); return err },
		"CreateMachine": func() error { _, err := b.CreateMachine(ctx, tui.CreateMachineRequest{Distro: "debian"}); return err },
		"CloneMachine": func() error {
			_, err := b.CloneMachine(ctx, tui.CloneMachineRequest{Source: "a", Name: "b"})
			return err
		},
		"RenameMachine": func() error {
			_, err := b.RenameMachine(ctx, tui.RenameMachineRequest{Name: "a", NewName: "b"})
			return err
		},
		"StartMachine":      func() error { _, err := b.StartMachine(ctx, "dev"); return err },
		"StopMachine":       func() error { _, err := b.StopMachine(ctx, tui.StopMachineRequest{Name: "dev"}); return err },
		"RestartMachine":    func() error { _, err := b.RestartMachine(ctx, "dev"); return err },
		"DeleteMachine":     func() error { _, err := b.DeleteMachine(ctx, tui.DeleteMachineRequest{Name: "dev"}); return err },
		"SetDefaultMachine": func() error { _, err := b.SetDefaultMachine(ctx, "dev"); return err },
		"MachineLogs":       func() error { _, err := b.MachineLogs(ctx, tui.MachineLogRequest{Machine: "dev"}); return err },
		"ListNetworks":      func() error { _, err := b.ListNetworks(ctx); return err },
		"GetNetwork":        func() error { _, err := b.GetNetwork(ctx, "lan"); return err },
		"ListEngines":       func() error { _, err := b.ListEngines(ctx); return err },
		"GetEngine":         func() error { _, err := b.GetEngine(ctx, "docker"); return err },
		"SetEngineState":    func() error { _, err := b.SetEngineState(ctx, "docker", "running"); return err },
		"EngineLogs":        func() error { _, err := b.EngineLogs(ctx, "docker", 10); return err },
		"DNSStatus":         func() error { _, err := b.DNSStatus(ctx); return err },
		"SetDNSEnabled":     func() error { _, err := b.SetDNSEnabled(ctx, true); return err },
		"SystemStatus":      func() error { _, err := b.SystemStatus(ctx); return err },
		"Doctor":            func() error { _, err := b.Doctor(ctx); return err },
		"WatchEvents":       func() error { _, err := b.WatchEvents(ctx, 0); return err },
		"Upload":            func() error { _, err := b.Upload(ctx, transfer); return err },
		"Download":          func() error { _, err := b.Download(ctx, transfer); return err },
	}
	for name, call := range calls {
		if call() == nil {
			t.Errorf("%s: want an error from a closed controller connection", name)
		}
	}
}
