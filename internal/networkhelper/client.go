package networkhelper

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
)

// DefaultSocketPath is the launch-daemon control socket for one configured user.
func DefaultSocketPath(uid int) string {
	return filepath.Join("/var/run/mach-network", strconv.Itoa(uid), "control.sock")
}

// Protocol versions are exported for diagnostics and compatibility checks.
const (
	ProtocolMajor = protocolMajor
	ProtocolMinor = protocolMinor
)

// Client is a serialized connection to mach-networkd.
type Client struct {
	conn   *net.UnixConn
	mu     sync.Mutex
	next   atomic.Uint64
	closed atomic.Bool
}

// Dial connects to the framed stream helper socket.
func Dial(ctx context.Context, socketPath string) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("dial network helper: %w", err)
	}
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, errors.New("network helper did not return Unix connection")
	}
	return &Client{conn: uc}, nil
}

func (c *Client) call(ctx context.Context, op operation, request any, out any) ([]int, error) {
	if c == nil || c.conn == nil || c.closed.Load() {
		return nil, errors.New("network helper client is closed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.next.Add(1)
	data, fds, err := exchange(ctx, c.conn, op, id, request)
	if err != nil {
		// The socket deadline mirrors ctx's and can fire a moment before ctx
		// reports it. Either way a reply may still arrive mid-frame, so the
		// stream can't be reused.
		if ctxErr := ctx.Err(); ctxErr != nil {
			_ = c.Close()
			return nil, ctxErr
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			_ = c.Close()
			return nil, context.DeadlineExceeded
		}
		return nil, err
	}
	if out != nil {
		if err := decodeJSON(data, out); err != nil {
			closeFDs(fds)
			return nil, err
		}
	}
	return fds, nil
}

func (c *Client) Hello(ctx context.Context) (HelloInfo, error) {
	var info HelloInfo
	_, err := c.call(ctx, opHello, struct {
		Major uint16 `json:"major"`
		Minor uint16 `json:"minor"`
	}{protocolMajor, protocolMinor}, &info)
	return info, err
}

func (c *Client) ListNetworks(ctx context.Context) ([]Network, error) {
	var raw []wireNetwork
	fds, err := c.call(ctx, opListNetworks, struct{}{}, &raw)
	closeFDs(fds)
	if err != nil {
		return nil, err
	}
	result := make([]Network, 0, len(raw))
	for _, w := range raw {
		n, err := parseWireNetwork(w)
		if err != nil {
			return nil, err
		}
		result = append(result, n)
	}
	return result, nil
}

func (c *Client) Attach(ctx context.Context, network, machineID string, mac net.HardwareAddr) (Attachment, *os.File, error) {
	var raw struct {
		Network wireNetwork `json:"network"`
		MAC     string      `json:"mac"`
		MTU     int         `json:"mtu"`
	}
	fds, err := c.call(ctx, opAttach, struct {
		Network   string `json:"network"`
		MachineID string `json:"machine_id"`
		MAC       string `json:"mac"`
	}{network, machineID, mac.String()}, &raw)
	if err != nil {
		return Attachment{}, nil, err
	}
	if len(fds) != 1 {
		closeFDs(fds)
		return Attachment{}, nil, errors.New("network helper attach returned an invalid fd count")
	}
	n, err := parseWireNetwork(raw.Network)
	if err != nil {
		closeFDs(fds)
		return Attachment{}, nil, err
	}
	attachedMAC, err := net.ParseMAC(raw.MAC)
	if err != nil || len(attachedMAC) != 6 {
		closeFDs(fds)
		return Attachment{}, nil, errors.New("network helper returned an invalid MAC")
	}
	file := os.NewFile(uintptr(fds[0]), "mach-network-attachment")
	return Attachment{Network: n, MAC: attachedMAC, MTU: raw.MTU}, file, nil
}

func (c *Client) Status(ctx context.Context, network string) ([]NetworkStatus, error) {
	var raw []struct {
		Network     wireNetwork `json:"network"`
		Attachments int         `json:"attachments"`
		Rx          uint64      `json:"rx"`
		Tx          uint64      `json:"tx"`
		Dropped     uint64      `json:"dropped"`
	}
	fds, err := c.call(ctx, opStatus, struct {
		Network string `json:"network"`
	}{network}, &raw)
	closeFDs(fds)
	if err != nil {
		return nil, err
	}
	result := make([]NetworkStatus, 0, len(raw))
	for _, item := range raw {
		n, err := parseWireNetwork(item.Network)
		if err != nil {
			return nil, err
		}
		result = append(result, NetworkStatus{Network: n, Attachments: item.Attachments, Rx: item.Rx, Tx: item.Tx, Dropped: item.Dropped})
	}
	return result, nil
}

func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	if c.closed.Swap(true) {
		return nil
	}
	return c.conn.Close()
}

func parseWireNetwork(w wireNetwork) (Network, error) {
	n := Network{Name: w.Name, Identity: w.Identity, Mode: w.Mode, BridgeInterface: w.BridgeInterface, MTU: w.MTU, Healthy: w.Healthy}
	if w.CIDR == "" {
		if w.Mode != "bridged" {
			return Network{}, errors.New("network helper returned an incomplete private network")
		}
		return n, nil
	}
	prefix, err := netip.ParsePrefix(w.CIDR)
	if err != nil {
		return Network{}, err
	}
	parse := func(s string) (netip.Addr, error) { return netip.ParseAddr(s) }
	n.CIDR = prefix
	if n.Gateway, err = parse(w.Gateway); err != nil {
		return Network{}, err
	}
	if n.DHCPStart, err = parse(w.DHCPStart); err != nil {
		return Network{}, err
	}
	if n.DHCPEnd, err = parse(w.DHCPEnd); err != nil {
		return Network{}, err
	}
	if n.PoolStart, err = parse(w.PoolStart); err != nil {
		return Network{}, err
	}
	if n.PoolEnd, err = parse(w.PoolEnd); err != nil {
		return Network{}, err
	}
	return n, nil
}
