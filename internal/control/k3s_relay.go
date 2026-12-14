package control

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const defaultK3sPort = 26443

type managedTCPRelay struct {
	listener net.Listener
	conn     *grpc.ClientConn
	cancel   context.CancelFunc
	done     chan error
}

func (s *server) startManagedK3sRelay(ctx context.Context, machine *api.Machine) error {
	if machine.GetName() != "mach-system" {
		return nil
	}
	if s.k3sRelay != nil {
		select {
		case <-s.k3sRelay.done:
			_ = s.k3sRelay.conn.Close()
			s.k3sRelay = nil
		default:
			return nil
		}
	}
	if err := authorizeManagedDockerRelay(s.root, machine.GetId()); err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	state, err := s.load()
	if err != nil {
		return err
	}
	port := state.Config.K3s.Port
	if port == 0 {
		port = defaultK3sPort
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if err != nil {
		return status.Errorf(codes.Unavailable, "bind K3s compatibility port: %v", err)
	}
	conn, err := Connect(s.root)
	if err != nil {
		listener.Close()
		return status.Errorf(codes.Unavailable, "connect K3s relay to controller: %v", err)
	}
	relayCtx, cancel := context.WithCancel(context.Background())
	relay := &managedTCPRelay{listener: listener, conn: conn, cancel: cancel, done: make(chan error, 1)}
	s.k3sRelay = relay
	go func() {
		relay.done <- serveK3sConnections(relayCtx, listener, api.NewMachineServiceClient(conn), machine.GetId())
		close(relay.done)
	}()
	return nil
}

func (s *server) stopManagedK3sRelay(ctx context.Context) error {
	relay := s.k3sRelay
	if relay == nil {
		return nil
	}
	relay.cancel()
	_ = relay.listener.Close()
	select {
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case err := <-relay.done:
		_ = relay.conn.Close()
		if s.k3sRelay == relay {
			s.k3sRelay = nil
		}
		return err
	}
}

func serveK3sConnections(ctx context.Context, listener net.Listener, client api.MachineServiceClient, id string) error {
	if err := serveGuestTCPConnections(ctx, listener, client, id, "127.0.0.1:6443"); err != nil {
		return fmt.Errorf("accept K3s compatibility connection: %w", err)
	}
	return nil
}

func serveGuestTCPConnections(ctx context.Context, listener net.Listener, client api.MachineServiceClient, id, address string) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	active := make(chan struct{}, 32)
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case active <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		workers.Go(func() {
			defer func() { <-active }()
			defer conn.Close()
			_ = proxyMachineConnection(ctx, client, id, conn, "tcp", address)
		})
	}
}
