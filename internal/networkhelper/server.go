package networkhelper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// Starter is injectable so all protocol and switching tests use fake interfaces.
type Starter func(Network) (Iface, error)

type networkRuntime struct {
	network     Network
	pump        *framePump
	mu          sync.Mutex
	attachments map[string]*endpoint
}

// Server owns one authenticated helper control socket and its network pumps.
type Server struct {
	config        Config
	listener      net.Listener
	networks      map[string]*networkRuntime
	start         Starter
	closed        atomic.Bool
	socketCreated bool
	closeOnce     sync.Once
	mu            sync.Mutex
	conns         map[net.Conn]struct{}
}

// NewServer validates the configuration and starts one interface per network.
// A starter is optional; tests pass a fake and production uses the Darwin vmnet starter.
func NewServer(config Config, starters ...Starter) (*Server, error) {
	if err := validateConfig(config); err != nil {
		return nil, err
	}
	starter := Starter(Start)
	if len(starters) != 0 && starters[0] != nil {
		starter = starters[0]
	}
	s := &Server{config: config, networks: make(map[string]*networkRuntime), start: starter}
	for _, n := range config.Networks {
		iface, err := starter(n)
		if err != nil {
			// One network that cannot start (an unplugged bridge interface,
			// say) must not take down the others: report it unhealthy.
			fmt.Fprintf(os.Stderr, "mach-networkd: start network %q: %v\n", n.Name, err)
			iface = failedIface{err: err}
		}
		s.networks[n.Name] = &networkRuntime{network: n, pump: newFramePump(n, iface), attachments: make(map[string]*endpoint)}
	}
	return s, nil
}

func validateConfig(c Config) error {
	if c.Version != 1 || c.UID < 0 || strings.TrimSpace(c.Socket) == "" || len(c.Networks) == 0 {
		return errors.New("invalid network helper configuration")
	}
	seenNames := map[string]bool{}
	seenIDs := map[string]bool{}
	for _, n := range c.Networks {
		if seenNames[n.Name] || seenIDs[n.Identity] {
			return errors.New("network names and identities must be unique")
		}
		seenNames[n.Name], seenIDs[n.Identity] = true, true
	}
	return nil
}

// ListenAndServe creates the configured socket and serves until ctx is canceled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := listenControl(s.config.Socket, s.config.UID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.socketCreated = true
	s.mu.Unlock()
	return s.Serve(ctx, ln)
}

// Serve serves an already-created listener. It is useful for short-path tests.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	defer s.Close()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.closed.Load() || ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	// Track the connection so Close ends it: clients see the helper go away
	// and their attachments detach, as when the process exits.
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		return
	}
	if s.conns == nil {
		s.conns = make(map[net.Conn]struct{})
	}
	s.conns[conn] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	// Attachments live as long as the control connection that made them: a
	// datagram socketpair gives no EOF when the VM side closes, so the
	// controller holds this connection for the VM's lifetime instead.
	var owned []*endpoint
	defer func() {
		for _, e := range owned {
			e.close()
		}
	}()
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return
	}
	if uid, err := peerUIDConn(uc); err != nil || uid != uint32(s.config.UID) {
		return
	}
	for {
		packet, fds, err := readPacket(context.Background(), uc)
		if err != nil {
			return
		}
		if len(fds) != 0 {
			closeFDs(fds)
			return
		}
		h, err := parseHeader(packet)
		if err != nil {
			return
		}
		if h.Major != protocolMajor {
			_ = s.reply(uc, h, false, fmt.Sprintf("protocol major mismatch: client %d, helper %d", h.Major, protocolMajor), nil, nil)
			return
		}
		if int(h.PayloadSize)+headerSize != len(packet) {
			_ = s.reply(uc, h, false, "invalid payload length", nil, nil)
			return
		}
		data, fd, e, err := s.dispatch(h, packet[headerSize:])
		if err != nil {
			_ = s.reply(uc, h, false, err.Error(), nil, nil)
			continue
		}
		if e != nil {
			owned = append(owned, e)
		}
		err = s.reply(uc, h, true, "", data, fd)
		if fd != nil {
			// The client holds its own copy now (or the send failed).
			_ = fd.Close()
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) dispatch(h header, payload []byte) ([]byte, *os.File, *endpoint, error) {
	switch operation(h.Op) {
	case opHello:
		var req struct {
			Major uint16 `json:"major"`
			Minor uint16 `json:"minor"`
		}
		if err := decodeJSON(payload, &req); err != nil {
			return nil, nil, nil, err
		}
		if req.Major != protocolMajor {
			return nil, nil, nil, fmt.Errorf("protocol major mismatch: client %d, helper %d", req.Major, protocolMajor)
		}
		b, err := encodeJSON(HelloInfo{Major: protocolMajor, Minor: protocolMinor, Build: "mach-networkd", Generation: configGeneration(s.config)})
		return b, nil, nil, err
	case opListNetworks:
		var req struct{}
		if err := decodeJSON(payload, &req); err != nil {
			return nil, nil, nil, err
		}
		result := make([]wireNetwork, 0, len(s.networks))
		for _, rt := range s.networks {
			// Health is the frame pump's live state, not the config's.
			result = append(result, makeWireNetwork(rt.pump.status().Network))
		}
		b, err := encodeJSON(result)
		return b, nil, nil, err
	case opAttach:
		var req struct {
			Network   string `json:"network"`
			MachineID string `json:"machine_id"`
			MAC       string `json:"mac"`
		}
		if err := decodeJSON(payload, &req); err != nil {
			return nil, nil, nil, err
		}
		return s.attach(req.Network, req.MachineID, req.MAC)
	case opStatus:
		var req struct {
			Network string `json:"network"`
		}
		if err := decodeJSON(payload, &req); err != nil {
			return nil, nil, nil, err
		}
		statuses := make([]NetworkStatus, 0, len(s.networks))
		for name, rt := range s.networks {
			if req.Network == "" || req.Network == name {
				statuses = append(statuses, rt.pump.status())
			}
		}
		if req.Network != "" && len(statuses) == 0 {
			return nil, nil, nil, errors.New("network not found")
		}
		raw := make([]struct {
			Network     wireNetwork `json:"network"`
			Attachments int         `json:"attachments"`
			Rx          uint64      `json:"rx"`
			Tx          uint64      `json:"tx"`
			Dropped     uint64      `json:"dropped"`
		}, 0, len(statuses))
		for _, status := range statuses {
			raw = append(raw, struct {
				Network     wireNetwork `json:"network"`
				Attachments int         `json:"attachments"`
				Rx          uint64      `json:"rx"`
				Tx          uint64      `json:"tx"`
				Dropped     uint64      `json:"dropped"`
			}{makeWireNetwork(status.Network), status.Attachments, status.Rx, status.Tx, status.Dropped})
		}
		b, err := encodeJSON(raw)
		return b, nil, nil, err
	default:
		return nil, nil, nil, fmt.Errorf("unknown operation %d", h.Op)
	}
}

func (s *Server) attach(name, machineID, macText string) ([]byte, *os.File, *endpoint, error) {
	rt := s.networks[name]
	if rt == nil {
		return nil, nil, nil, errors.New("network not found")
	}
	if strings.TrimSpace(machineID) == "" || len(machineID) > 128 {
		return nil, nil, nil, errors.New("invalid machine id")
	}
	mac, err := net.ParseMAC(macText)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac[0]&2 == 0 {
		return nil, nil, nil, errors.New("MAC must be a locally administered unicast address")
	}
	if !rt.pump.healthy.Load() {
		return nil, nil, nil, errors.New("network is unhealthy")
	}
	key := mac.String()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, e := range rt.attachments {
		if macEqual(e.mac[:], mac) {
			return nil, nil, nil, errors.New("MAC is already attached")
		}
	}
	fd, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create attachment socketpair: %w", err)
	}
	serverFile, clientFile := os.NewFile(uintptr(fd[0]), "network-peer"), os.NewFile(uintptr(fd[1]), "network-attachment")
	e := rt.pump.attach(serverFile, mac)
	if e == nil {
		_ = clientFile.Close()
		return nil, nil, nil, errors.New("network is closed")
	}
	attachmentKey := machineID + "\x00" + key
	e.detach = func() {
		rt.mu.Lock()
		delete(rt.attachments, attachmentKey)
		rt.mu.Unlock()
	}
	rt.attachments[attachmentKey] = e
	data, err := encodeJSON(struct {
		Network wireNetwork `json:"network"`
		MAC     string      `json:"mac"`
		MTU     int         `json:"mtu"`
	}{makeWireNetwork(rt.pump.status().Network), key, rt.network.MTU})
	if err != nil {
		e.detach = nil
		e.close()
		_ = clientFile.Close()
		return nil, nil, nil, err
	}
	return data, clientFile, e, nil
}

func (s *Server) reply(conn *net.UnixConn, request header, ok bool, message string, data []byte, fd *os.File) error {
	b, err := encodeJSON(response{OK: ok, Error: message, Data: data})
	if err != nil {
		return err
	}
	h := header{Magic: protocolMagic, Major: protocolMajor, Minor: protocolMinor, Op: request.Op | responseFlag, RequestID: request.RequestID, PayloadSize: uint32(len(b))}
	packet := append(h.marshal(), b...)
	var oob []byte
	if fd != nil {
		oob = unix.UnixRights(int(fd.Fd()))
	}
	n, _, err := conn.WriteMsgUnix(packet, oob, nil)
	if err != nil {
		return err
	}
	if n != len(packet) {
		return io.ErrShortWrite
	}
	if fd != nil {
		_ = fd.Close()
	}
	return nil
}

// Close disconnects attachments, stops vmnet interfaces and removes the socket.
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.mu.Lock()
		if s.listener != nil {
			_ = s.listener.Close()
		}
		for conn := range s.conns {
			_ = conn.Close()
		}
		s.mu.Unlock()
		for _, rt := range s.networks {
			rt.pump.close()
		}
		s.mu.Lock()
		socketCreated := s.socketCreated
		s.mu.Unlock()
		if socketCreated && s.config.Socket != "" {
			if e := os.Remove(s.config.Socket); e != nil && !errors.Is(e, os.ErrNotExist) {
				err = e
			}
		}
	})
	return err
}

func listenControl(path string, uid int) (net.Listener, error) {
	if path == "" || filepath.Base(path) == "." {
		return nil, errors.New("invalid control socket path")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("control socket path is a symlink")
		}
		return nil, errors.New("control socket already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, fmt.Errorf("create control socket directory: %w", err)
	}
	if err := os.Chmod(parent, 0o755); err != nil {
		return nil, err
	}
	if os.Geteuid() == 0 {
		info, err := os.Stat(parent)
		if err != nil {
			return nil, fmt.Errorf("stat control socket directory: %w", err)
		}
		if !rootOwned(info) || info.Mode().Perm()&0o022 != 0 {
			return nil, errors.New("control socket directory must be root-owned and mode 0755")
		}
	} else if uid != os.Geteuid() {
		return nil, errors.New("unprivileged helper cannot create a socket for another uid")
	}
	old := unix.Umask(0o077)
	ln, err := net.Listen("unix", path)
	unix.Umask(old)
	if err != nil {
		return nil, fmt.Errorf("listen control socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	if err := os.Chown(path, uid, -1); err != nil && os.Geteuid() == 0 {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func makeWireNetwork(n Network) wireNetwork {
	w := wireNetwork{Name: n.Name, Identity: n.Identity, Mode: n.Mode, MTU: n.MTU, Healthy: n.Healthy, BridgeInterface: n.BridgeInterface}
	if n.CIDR.IsValid() {
		w.CIDR = n.CIDR.String()
		w.Gateway = n.Gateway.String()
		w.DHCPStart = n.DHCPStart.String()
		w.DHCPEnd = n.DHCPEnd.String()
		w.PoolStart = n.PoolStart.String()
		w.PoolEnd = n.PoolEnd.String()
	}
	return w
}

type wireNetwork struct {
	Name            string `json:"name"`
	Identity        string `json:"identity"`
	Mode            string `json:"mode"`
	CIDR            string `json:"cidr,omitempty"`
	Gateway         string `json:"gateway,omitempty"`
	DHCPStart       string `json:"dhcp_start,omitempty"`
	DHCPEnd         string `json:"dhcp_end,omitempty"`
	PoolStart       string `json:"pool_start,omitempty"`
	PoolEnd         string `json:"pool_end,omitempty"`
	BridgeInterface string `json:"bridge_interface,omitempty"`
	MTU             int    `json:"mtu"`
	Healthy         bool   `json:"healthy"`
}

func configGeneration(c Config) string {
	return fmt.Sprintf("v%d-%d", c.Version, len(c.Networks))
}

// failedIface stands in for a network whose interface failed to start, so the
// frame pump marks it unhealthy at once.
type failedIface struct{ err error }

func (f failedIface) Read([]byte) (int, error)  { return 0, f.err }
func (f failedIface) Write([]byte) (int, error) { return 0, f.err }
func (f failedIface) Close() error              { return nil }
