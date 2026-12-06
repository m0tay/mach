package control

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
)

// lateIPGuest reports no address for the first few health calls, like a guest
// whose agent is up before DHCP finishes.
type lateIPGuest struct {
	guest.GuestServiceClient
	calls    atomic.Int32
	emptyFor int32
	id       string
}

func (g *lateIPGuest) Health(context.Context, *guest.HealthRequest, ...grpc.CallOption) (*guest.HealthResponse, error) {
	response := &guest.HealthResponse{MachineId: g.id}
	if g.calls.Add(1) > g.emptyFor {
		response.IpAddresses = []string{"192.168.64.7"}
	}
	return response, nil
}

// Regression: the controller kept the empty address captured at readiness, so
// `machctl vm inspect` reported no IP for a running VM.
func TestPollGuestIPWaitsForLateAddress(t *testing.T) {
	client := &lateIPGuest{emptyFor: 3, id: "vm-1"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if got := pollGuestIP(ctx, client, "vm-1", time.Millisecond); got != "192.168.64.7" {
		t.Fatalf("pollGuestIP = %q after %d calls", got, client.calls.Load())
	}
}

func TestPollGuestIPStopsOnIdentityMismatchAndDeadline(t *testing.T) {
	if got := pollGuestIP(t.Context(), &lateIPGuest{id: "other"}, "vm-1", time.Millisecond); got != "" {
		t.Fatalf("mismatched identity returned %q", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if got := pollGuestIP(ctx, &lateIPGuest{emptyFor: 1 << 30, id: "vm-1"}, "vm-1", time.Millisecond); got != "" {
		t.Fatalf("address-less guest returned %q", got)
	}
}

func TestSetIPAddressOnlyUpdatesCurrentReadyWorker(t *testing.T) {
	current := &managedWorker{ready: true}
	stale := &managedWorker{ready: true}
	registry := workerRegistry{byID: map[string]*managedWorker{"vm-1": current}}
	if registry.setIPAddress("vm-1", stale, "10.0.0.1") {
		t.Fatal("recorded an address for a replaced worker")
	}
	if !registry.setIPAddress("vm-1", current, "10.0.0.2") || current.ipAddress != "10.0.0.2" {
		t.Fatalf("address not recorded: %q", current.ipAddress)
	}
	if registry.setIPAddress("vm-1", current, "10.0.0.3") || current.ipAddress != "10.0.0.2" {
		t.Fatal("overwrote a known address")
	}
	current.stopping, current.ipAddress = true, ""
	if registry.setIPAddress("vm-1", current, "10.0.0.4") {
		t.Fatal("recorded an address for a stopping worker")
	}
}
