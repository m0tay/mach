package control

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/logx"
	"github.com/m0tay/mach/internal/portfwd"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	defaultProxyAddress    = "127.0.0.1:28080"
	portForwardPollBudget  = 2 * time.Second
	portForwardMaxFailures = 3
)

var portForwardInterval = time.Second

type managedPortForwarding struct {
	conn      *grpc.ClientConn
	forwarder *portfwd.Forwarder
	proxy     *portfwd.Proxy
	cancel    context.CancelFunc
	done      chan struct{}

	mu     sync.Mutex
	routes []portfwd.Route
	states map[uint16]string
}

// ProxyAddress returns the address of the controller HTTP proxy for *.mach.local.
func ProxyAddress() string {
	if address := os.Getenv("MACH_PROXY_ADDRESS"); address != "" {
		return address
	}
	return defaultProxyAddress
}

// portForwardingRoutes returns the supervisor's cached routes. DNS queries
// call it, so it never waits for an engine transition holding engineMu.
func (s *server) portForwardingRoutes() []portfwd.Route {
	if !s.engineMu.TryRLock() {
		return nil
	}
	defer s.engineMu.RUnlock()
	if s.portForwarding == nil {
		return nil
	}
	s.portForwarding.mu.Lock()
	defer s.portForwarding.mu.Unlock()
	return slices.Clone(s.portForwarding.routes)
}

// startManagedPortForwarding forwards Docker-published ports and serves the
// HTTP proxy while the managed Docker relay runs. Callers hold engineMu.
func (s *server) startManagedPortForwarding(machineID string) {
	if s.portForwarding != nil {
		return
	}
	conn, err := Connect(s.root)
	if err != nil {
		s.events.publish("portforward.unavailable", "docker", err.Error(), timestamppb.Now())
		return
	}
	client := api.NewMachineServiceClient(conn)
	handle := func(ctx context.Context, c net.Conn, port uint16) error {
		return proxyMachineConnection(ctx, client, machineID, c, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	}
	ctx, cancel := context.WithCancel(context.Background())
	pf := &managedPortForwarding{conn: conn, cancel: cancel, done: make(chan struct{}), states: map[uint16]string{}}
	// Handler errors are connection-level noise and are not reported.
	pf.forwarder = portfwd.NewForwarder("127.0.0.1", func(ctx context.Context, c net.Conn, port uint16) error {
		_ = handle(ctx, c, port)
		return nil
	}, func(port uint16, err error) { s.reportPortForward(pf, port, err) })
	socket := filepath.Join(s.root, "run", "docker.sock")
	address := ProxyAddress()
	proxy, err := portfwd.ListenProxy(address, func(ctx context.Context, host string) (uint16, bool, error) {
		pf.mu.Lock()
		routes := pf.routes
		pf.mu.Unlock()
		if len(routes) == 0 {
			fetchCtx, cancel := context.WithTimeout(ctx, portForwardPollBudget)
			defer cancel()
			var err error
			if routes, err = portfwd.FetchContainers(fetchCtx, socket); err != nil {
				return 0, false, err
			}
		}
		port, ok := portfwd.Lookup(host, routes)
		return port, ok, nil
	}, handle)
	if err != nil {
		s.events.publish("proxy.unavailable", address, err.Error(), timestamppb.Now())
	} else {
		pf.proxy = proxy
		go func() { defer logx.Recover("port forwarding proxy"); _ = proxy.Serve(ctx) }()
		logx.From(ctx).Info("port forwarding listener started", "address", proxy.Addr().String())
		s.events.publish("proxy.started", proxy.Addr().String(), "", timestamppb.Now())
	}
	s.portForwarding = pf
	go func() {
		defer logx.Recover("port forwarding supervisor")
		defer close(pf.done)
		pollPortForwarding(ctx, pf, socket)
	}()
}

func pollPortForwarding(ctx context.Context, pf *managedPortForwarding, socket string) {
	ticker := time.NewTicker(portForwardInterval)
	defer ticker.Stop()
	failures := 0
	for {
		pollCtx, cancel := context.WithTimeout(ctx, portForwardPollBudget)
		routes, err := portfwd.FetchContainers(pollCtx, socket)
		cancel()
		// A failed poll keeps the previous listeners until the relay looks gone.
		if err != nil {
			if failures++; failures == portForwardMaxFailures {
				pf.mu.Lock()
				pf.routes = nil
				pf.mu.Unlock()
				pf.forwarder.Reconcile(ctx, nil)
			}
		} else {
			failures = 0
			ports := portfwd.PublishedPorts(routes)
			pf.mu.Lock()
			pf.routes = routes
			for port := range pf.states {
				if !slices.Contains(ports, port) {
					delete(pf.states, port)
				}
			}
			pf.mu.Unlock()
			pf.forwarder.Reconcile(ctx, ports)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reportPortForward publishes bind results once per state change because
// Reconcile retries failed binds on every poll.
func (s *server) reportPortForward(pf *managedPortForwarding, port uint16, err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	pf.mu.Lock()
	previous, seen := pf.states[port]
	pf.states[port] = message
	pf.mu.Unlock()
	if seen && previous == message {
		return
	}
	kind := "portforward.bound"
	if err != nil {
		kind = "portforward.unavailable"
	}
	s.events.publish(kind, strconv.Itoa(int(port)), message, timestamppb.Now())
}

// stopManagedPortForwarding is idempotent. Callers hold engineMu.
func (s *server) stopManagedPortForwarding() {
	pf := s.portForwarding
	if pf == nil {
		return
	}
	s.portForwarding = nil
	pf.cancel()
	<-pf.done
	if pf.proxy != nil {
		_ = pf.proxy.Close()
	}
	pf.forwarder.Close()
	_ = pf.conn.Close()
	s.events.publish("portforward.stopped", "docker", "", timestamppb.Now())
	logx.From(context.Background()).Info("port forwarding listener stopped")
}
