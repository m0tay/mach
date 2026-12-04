package machdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultTCPTimeout        = 5 * time.Second
	defaultMaxTCPConnections = 32
)

// ServerOptions configures a loopback-only DNS server. A zero value binds an
// ephemeral port on 127.0.0.1 with conservative TCP limits.
type ServerOptions struct {
	Address           string
	TCPTimeout        time.Duration
	MaxTCPConnections int
}

// Server serves one Handler over UDP and TCP on the same loopback port.
type Server struct {
	handler       *Handler
	udp           net.PacketConn
	tcp           net.Listener
	tcpTimeout    time.Duration
	tcpSlots      chan struct{}
	started       atomic.Bool
	closeOnce     sync.Once
	connectionsMu sync.Mutex
	connections   map[net.Conn]struct{}
	closed        bool
	handlers      sync.WaitGroup
}

// Listen binds UDP and TCP sockets on one numeric loopback address. Serve must
// be called to process requests.
func Listen(handler *Handler, options ServerOptions) (*Server, error) {
	if handler == nil || handler.lookup == nil {
		return nil, errors.New("DNS handler is not configured")
	}
	address := options.Address
	if address == "" {
		address = "127.0.0.1:0"
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("parse DNS listen address: %w", err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("DNS listen address %q must use a numeric loopback IP", address)
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return nil, fmt.Errorf("parse DNS listen port: %w", err)
	}

	timeout := options.TCPTimeout
	if timeout < 0 {
		return nil, errors.New("DNS TCP timeout must not be negative")
	}
	if timeout == 0 {
		timeout = defaultTCPTimeout
	}
	maximum := options.MaxTCPConnections
	if maximum < 0 {
		return nil, errors.New("maximum DNS TCP connections must not be negative")
	}
	if maximum == 0 {
		maximum = defaultMaxTCPConnections
	}

	networkSuffix := "6"
	if ip.Is4() {
		networkSuffix = "4"
	}
	attempts := 1
	if port == "0" {
		// TCP and UDP have separate ephemeral-port allocators. Retry if the TCP
		// choice is already occupied by an unrelated UDP listener.
		attempts = 16
	}
	var tcpListener net.Listener
	var udpListener net.PacketConn
	for attempt := 0; attempt < attempts; attempt++ {
		tcpListener, err = net.Listen("tcp"+networkSuffix, address)
		if err != nil {
			return nil, fmt.Errorf("listen for DNS TCP: %w", err)
		}
		boundPort := tcpListener.Addr().(*net.TCPAddr).Port
		udpAddress := net.JoinHostPort(host, strconv.Itoa(boundPort))
		udpListener, err = net.ListenPacket("udp"+networkSuffix, udpAddress)
		if err == nil {
			break
		}
		_ = tcpListener.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("listen for DNS UDP: %w", err)
	}
	return &Server{
		handler: handler, udp: udpListener, tcp: tcpListener,
		tcpTimeout: timeout, tcpSlots: make(chan struct{}, maximum),
		connections: make(map[net.Conn]struct{}),
	}, nil
}

// Addr returns the shared UDP and TCP listen address.
func (s *Server) Addr() net.Addr {
	if s == nil || s.tcp == nil {
		return nil
	}
	return s.tcp.Addr()
}

// Serve processes requests until ctx is cancelled, Close is called, or a
// listener fails. A Server may be served only once.
func (s *Server) Serve(ctx context.Context) error {
	if s == nil || s.udp == nil || s.tcp == nil {
		return errors.New("DNS server is not listening")
	}
	if !s.started.CompareAndSwap(false, true) {
		return errors.New("DNS server is already serving or has stopped")
	}
	results := make(chan error, 2)
	go func() { results <- s.serveUDP() }()
	go func() { results <- s.serveTCP() }()
	stopCancellation := context.AfterFunc(ctx, func() {
		_ = s.Close()
	})
	defer stopCancellation()

	first := <-results
	_ = s.Close()
	second := <-results
	s.handlers.Wait()
	if ctx.Err() != nil {
		return nil
	}
	for _, err := range []error{first, second} {
		if err != nil && !errors.Is(err, net.ErrClosed) {
			return err
		}
	}
	return nil
}

// Close stops the listeners and any active TCP requests.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	var result error
	s.closeOnce.Do(func() {
		s.connectionsMu.Lock()
		s.closed = true
		for connection := range s.connections {
			result = errors.Join(result, connection.Close())
		}
		s.connectionsMu.Unlock()
		if s.udp != nil {
			result = errors.Join(result, s.udp.Close())
		}
		if s.tcp != nil {
			result = errors.Join(result, s.tcp.Close())
		}
	})
	return result
}

func (s *Server) serveUDP() error {
	buffer := make([]byte, MaxMessageSize+1)
	for {
		size, peer, err := s.udp.ReadFrom(buffer)
		if err != nil {
			return err
		}
		response, err := s.handler.HandleMessage(buffer[:size])
		if err != nil {
			continue
		}
		if _, err := s.udp.WriteTo(response, peer); err != nil {
			return err
		}
	}
}

func (s *Server) serveTCP() error {
	for {
		connection, err := s.tcp.Accept()
		if err != nil {
			return err
		}
		select {
		case s.tcpSlots <- struct{}{}:
			s.connectionsMu.Lock()
			if s.closed {
				s.connectionsMu.Unlock()
				<-s.tcpSlots
				_ = connection.Close()
				continue
			}
			s.connections[connection] = struct{}{}
			s.connectionsMu.Unlock()
			s.handlers.Add(1)
			go s.handleTCP(connection)
		default:
			_ = connection.Close()
		}
	}
}

func (s *Server) handleTCP(connection net.Conn) {
	defer func() {
		_ = connection.Close()
		s.connectionsMu.Lock()
		delete(s.connections, connection)
		s.connectionsMu.Unlock()
		<-s.tcpSlots
		s.handlers.Done()
	}()
	if err := connection.SetDeadline(time.Now().Add(s.tcpTimeout)); err != nil {
		return
	}
	query, err := ReadTCPMessage(connection)
	if err != nil {
		return
	}
	response, err := s.handler.HandleMessage(query)
	if err != nil {
		return
	}
	_ = WriteTCPMessage(connection, response)
}
