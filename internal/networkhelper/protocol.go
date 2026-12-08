package networkhelper

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"
)

const (
	protocolMajor uint16 = 1
	protocolMinor uint16 = 0
	maxMessage           = 16 * 1024
	headerSize           = 24
	responseFlag  uint16 = 0x8000
)

var protocolMagic = [4]byte{'M', 'N', 'E', 'T'}

type operation uint16

const (
	opHello operation = iota + 1
	opListNetworks
	opAttach
	opStatus
)

// Network is a declarative helper network.
type Network struct {
	Name            string
	Identity        string
	Mode            string
	CIDR            netipPrefix `json:"-"`
	Gateway         netipAddr   `json:"-"`
	DHCPStart       netipAddr   `json:"-"`
	DHCPEnd         netipAddr   `json:"-"`
	PoolStart       netipAddr   `json:"-"`
	PoolEnd         netipAddr   `json:"-"`
	BridgeInterface string
	MTU             int
	Healthy         bool
}

// netipAddr and netipPrefix are aliases kept private so the wire format cannot
// accidentally expose Go's implementation details. The public accessors below
// use the standard net/netip values.
type netipAddr = netip.Addr
type netipPrefix = netip.Prefix

// Attachment describes the metadata returned with an attached datagram fd.
type Attachment struct {
	Network Network
	MAC     net.HardwareAddr
	MTU     int
}

// HelloInfo is the negotiated helper protocol and configuration generation.
type HelloInfo struct {
	Major      uint16
	Minor      uint16
	Build      string
	Generation string
}

// NetworkStatus contains health and bounded packet counters for one network.
type NetworkStatus struct {
	Network     Network
	Attachments int
	Rx          uint64
	Tx          uint64
	Dropped     uint64
}

type header struct {
	Magic       [4]byte
	Major       uint16
	Minor       uint16
	Op          uint16
	Reserved    uint16
	RequestID   uint64
	PayloadSize uint32
}

func (h header) marshal() []byte {
	b := make([]byte, headerSize)
	copy(b[:4], h.Magic[:])
	binary.BigEndian.PutUint16(b[4:6], h.Major)
	binary.BigEndian.PutUint16(b[6:8], h.Minor)
	binary.BigEndian.PutUint16(b[8:10], h.Op)
	binary.BigEndian.PutUint16(b[10:12], h.Reserved)
	binary.BigEndian.PutUint64(b[12:20], h.RequestID)
	binary.BigEndian.PutUint32(b[20:24], h.PayloadSize)
	return b
}

func parseHeader(b []byte) (header, error) {
	if len(b) < headerSize {
		return header{}, errors.New("network helper: short header")
	}
	var h header
	copy(h.Magic[:], b[:4])
	h.Major = binary.BigEndian.Uint16(b[4:6])
	h.Minor = binary.BigEndian.Uint16(b[6:8])
	h.Op = binary.BigEndian.Uint16(b[8:10])
	h.Reserved = binary.BigEndian.Uint16(b[10:12])
	h.RequestID = binary.BigEndian.Uint64(b[12:20])
	h.PayloadSize = binary.BigEndian.Uint32(b[20:24])
	if h.Magic != protocolMagic {
		return header{}, errors.New("network helper: invalid protocol magic")
	}
	if h.Reserved != 0 {
		return header{}, errors.New("network helper: non-zero reserved header bits")
	}
	if h.PayloadSize > maxMessage-headerSize {
		return header{}, errors.New("network helper: message exceeds 16 KiB")
	}
	return h, nil
}

type response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

func encodeJSON(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(b)+headerSize > maxMessage {
		return nil, errors.New("network helper: message exceeds 16 KiB")
	}
	return b, nil
}

func decodeJSON(b []byte, v any) error {
	if len(b) == 0 {
		return errors.New("network helper: empty payload")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("network helper: decode payload: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("network helper: trailing payload data")
		}
		return fmt.Errorf("network helper: trailing payload data: %w", err)
	}
	return nil
}

func exchange(ctx context.Context, conn *net.UnixConn, op operation, requestID uint64, payload any) ([]byte, []int, error) {
	b, err := encodeJSON(payload)
	if err != nil {
		return nil, nil, err
	}
	h := header{Magic: protocolMagic, Major: protocolMajor, Minor: protocolMinor, Op: uint16(op), RequestID: requestID, PayloadSize: uint32(len(b))}
	if err := writePacket(ctx, conn, append(h.marshal(), b...)); err != nil {
		return nil, nil, err
	}
	packet, fds, err := readPacket(ctx, conn)
	if err != nil {
		return nil, nil, err
	}
	rh, err := parseHeader(packet)
	if err != nil {
		closeFDs(fds)
		return nil, nil, err
	}
	if rh.Op != uint16(op)|responseFlag || rh.RequestID != requestID || int(rh.PayloadSize)+headerSize != len(packet) {
		closeFDs(fds)
		return nil, nil, errors.New("network helper: invalid response envelope")
	}
	var r response
	if err := decodeJSON(packet[headerSize:], &r); err != nil {
		closeFDs(fds)
		return nil, nil, err
	}
	if !r.OK {
		closeFDs(fds)
		if r.Error == "" {
			return nil, nil, errors.New("network helper: request failed")
		}
		return nil, nil, errors.New(r.Error)
	}
	if (op == opAttach && len(fds) != 1) || (op != opAttach && len(fds) != 0) {
		closeFDs(fds)
		return nil, nil, errors.New("network helper returned an unexpected fd count")
	}
	return r.Data, fds, nil
}

func writePacket(ctx context.Context, conn *net.UnixConn, packet []byte) error {
	return withDeadline(ctx, conn, func() error {
		for len(packet) != 0 {
			n, err := conn.Write(packet)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			packet = packet[n:]
		}
		return nil
	})
}

func readPacket(ctx context.Context, conn *net.UnixConn) ([]byte, []int, error) {
	var packet []byte
	var fds []int
	err := withDeadline(ctx, conn, func() error {
		headerBytes := make([]byte, headerSize)
		oob := make([]byte, 256)
		read := 0
		for read < len(headerBytes) {
			n, oobn, flags, _, err := conn.ReadMsgUnix(headerBytes[read:], oob)
			if err != nil {
				return err
			}
			if flags&unix.MSG_TRUNC != 0 || flags&unix.MSG_CTRUNC != 0 {
				return errors.New("network helper: truncated stream message")
			}
			if oobn != 0 {
				got, err := parseFDs(oob[:oobn])
				if err != nil {
					return err
				}
				fds = append(fds, got...)
			}
			if n == 0 {
				return io.ErrUnexpectedEOF
			}
			read += n
		}
		h, err := parseHeader(headerBytes)
		if err != nil {
			return err
		}
		packet = make([]byte, headerSize+int(h.PayloadSize))
		copy(packet, headerBytes)
		_, err = io.ReadFull(conn, packet[headerSize:])
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		closeFDs(fds)
		return nil, nil, err
	}
	return packet, fds, nil
}

func parseFDs(oob []byte) ([]int, error) {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return nil, fmt.Errorf("network helper: parse ancillary data: %w", err)
	}
	var fds []int
	for _, msg := range msgs {
		got, err := unix.ParseUnixRights(&msg)
		if err != nil {
			closeFDs(fds)
			return nil, fmt.Errorf("network helper: parse received fd: %w", err)
		}
		fds = append(fds, got...)
	}
	return fds, nil
}

func withDeadline(ctx context.Context, conn *net.UnixConn, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
		defer conn.SetDeadline(time.Time{})
	} else {
		cancel := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = conn.SetDeadline(time.Now())
			case <-cancel:
			}
		}()
		defer close(cancel)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fn(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	return nil
}

func closeFDs(fds []int) {
	for _, fd := range fds {
		_ = unix.Close(fd)
	}
}
