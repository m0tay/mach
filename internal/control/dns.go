package control

import (
	"context"
	"net/netip"
	"os"
	"strings"

	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/logx"
	"github.com/m0tay/mach/internal/machdns"
	"github.com/m0tay/mach/internal/portfwd"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const defaultDNSAddress = "127.0.0.1:5354"

type managedDNS struct {
	server *machdns.Server
	cancel context.CancelFunc
	done   chan error
}

// DNSAddress returns the loopback address used by the controller DNS service.
func DNSAddress() string {
	if address := os.Getenv("MACH_DNS_ADDRESS"); address != "" {
		return address
	}
	return defaultDNSAddress
}

func (s *server) setDNSPolicy(ctx context.Context, enabled bool) error {
	s.dnsMu.Lock()
	defer s.dnsMu.Unlock()

	unlockMetadata := s.lockMetadata(ctx, "dns policy")
	state, err := legacy.Load(s.root)
	if err == nil {
		err = patchConfig(s.root, "dns.enabled", enabled)
	}
	unlockMetadata()
	if err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	if enabled {
		err = s.startDNSLocked()
	} else {
		err = s.stopDNSLocked(ctx)
	}
	if err == nil {
		return nil
	}
	// Keep persisted policy aligned with the listener when reconciliation fails.
	unlockMetadata = s.lockMetadata(ctx, "dns policy rollback")
	rollbackErr := patchConfig(s.root, "dns.enabled", state.Config.DNSEnabled)
	unlockMetadata()
	if rollbackErr != nil {
		return status.Errorf(codes.Internal, "%v; roll back DNS policy: %v", err, rollbackErr)
	}
	return status.Error(codes.Unavailable, err.Error())
}

func (s *server) startDNSLocked() error {
	if s.dns != nil {
		return nil
	}
	handler, err := machdns.New("mach.local.", s.lookupDNS)
	if err != nil {
		return err
	}
	listener, err := machdns.Listen(handler, machdns.ServerOptions{Address: s.dnsAddress})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	managed := &managedDNS{server: listener, cancel: cancel, done: make(chan error, 1)}
	s.dns = managed
	go func() { defer logx.Recover("dns"); managed.done <- listener.Serve(ctx) }()
	logx.From(context.Background()).Info("dns listener started", "address", listener.Addr().String())
	s.events.publish("dns.started", "mach.local", listener.Addr().String(), timestamppb.Now())
	return nil
}

func (s *server) stopDNSLocked(ctx context.Context) error {
	managed := s.dns
	if managed == nil {
		return nil
	}
	s.dns = nil
	managed.cancel()
	_ = managed.server.Close()
	// The listener is closed and detached here, so the stop has succeeded even
	// if ctx ends or Serve reports a late error; failing would roll persisted
	// policy back to enabled and contradict the stopped listener.
	select {
	case <-managed.done:
	case <-ctx.Done():
	}
	s.events.publish("dns.stopped", "mach.local", "", timestamppb.Now())
	logx.From(ctx).Info("dns listener stopped")
	return nil
}

func (s *server) lookupDNS(name string) (netip.Addr, bool) {
	const suffix = ".mach.local."
	if len(name) <= len(suffix) || !strings.EqualFold(name[len(name)-len(suffix):], suffix) {
		return netip.Addr{}, false
	}
	label := name[:len(name)-len(suffix)]
	if label == "" {
		return netip.Addr{}, false
	}
	state, err := s.load()
	if err != nil {
		return netip.Addr{}, false
	}
	if !strings.Contains(label, ".") {
		for _, machine := range state.Machines {
			if !strings.EqualFold(machine.Config.Name, label) {
				continue
			}
			runtimeState, address := s.workers.snapshot(machine.ID)
			ip, parseErr := netip.ParseAddr(address)
			if runtimeState != "running" || parseErr != nil || !ip.Is4() {
				return netip.Addr{}, false
			}
			return ip.Unmap(), true
		}
	}
	if _, ok := portfwd.Match(label+suffix, s.portForwardingRoutes()); ok {
		return netip.MustParseAddr("127.0.0.1"), true
	}
	return netip.Addr{}, false
}
