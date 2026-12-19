// Package guest implements the Linux side of the Mach guest protocol.
package guest

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/version"
	"github.com/mdlayher/vsock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	maxMessage             = 4 << 20
	maxChunk               = 64 << 10
	transferChunk          = 256 << 10
	streamWindow           = 4 << 20
	maxExec                = 32
	seedIdentityCapability = "seed-identity-v1"
)

type Agent struct {
	api.UnimplementedGuestServiceServer
	machineID         string
	defaultUser       string
	started           time.Time
	executions        chan struct{}
	transfers         chan struct{}
	proxies           chan struct{}
	shutdownMu        sync.Mutex
	shutdownRequested *bool
	requestShutdown   func(context.Context, bool) error
}

func Listen(ctx context.Context, port uint32, machineID, defaultUser string) error {
	listener, err := vsock.Listen(port, nil)
	if err != nil {
		return err
	}
	defer listener.Close()
	return serve(ctx, hostListener{listener}, machineID, defaultUser)
}

func serve(ctx context.Context, listener net.Listener, machineID, defaultUser string) error {
	server := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxMessage), grpc.MaxSendMsgSize(maxMessage),
		grpc.MaxConcurrentStreams(maxExec),
		grpc.InitialWindowSize(streamWindow), grpc.InitialConnWindowSize(2*streamWindow), grpc.UnaryInterceptor(requireDeadline),
	)
	api.RegisterGuestServiceServer(server, &Agent{
		machineID: machineID, defaultUser: defaultUser, started: time.Now(), executions: make(chan struct{}, maxExec),
		transfers: make(chan struct{}, 8), proxies: make(chan struct{}, 16),
		requestShutdown: requestGuestShutdown,
	})
	stop := context.AfterFunc(ctx, server.Stop)
	defer stop()
	if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

func requireDeadline(ctx context.Context, request any, _ *grpc.UnaryServerInfo, handle grpc.UnaryHandler) (any, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, status.Error(codes.InvalidArgument, "unary RPC requires a deadline")
	}
	return handle(ctx, request)
}

func (a *Agent) Health(ctx context.Context, _ *api.HealthRequest) (*api.HealthResponse, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "enumerate guest network addresses: %v", err)
	}
	byInterface := make(map[string][]net.Addr, len(interfaces))
	for _, link := range interfaces {
		if addresses, err := link.Addrs(); err == nil {
			byInterface[link.Name] = addresses
		}
	}
	result := globalIPv4Addresses(nicAddresses(byInterface, func(name string) bool {
		_, err := os.Stat("/sys/class/net/" + name + "/device")
		return err == nil
	}))
	if connection, err := (&net.Dialer{}).DialContext(ctx, "udp4", "192.0.2.1:9"); err == nil {
		if local, ok := connection.LocalAddr().(*net.UDPAddr); ok {
			result = prioritizeAddress(result, local.IP.String())
		}
		connection.Close()
	}
	return &api.HealthResponse{
		Version: version.Version, MachineId: a.machineID, UptimeSeconds: uint64(time.Since(a.started) / time.Second),
		Capabilities: []string{seedIdentityCapability}, IpAddresses: result,
	}, nil
}

type hostListener struct {
	net.Listener
}

func (l hostListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if peer, ok := conn.RemoteAddr().(*vsock.Addr); ok && peer.ContextID == vsock.Host {
			return conn, nil
		}
		conn.Close()
	}
}
