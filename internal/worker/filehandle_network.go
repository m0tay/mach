package worker

import (
	"fmt"
	"net"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// NetworkAttachmentFD is the inherited descriptor reserved for a named NIC.
const NetworkAttachmentFD = 4

// FileHandleNetwork is the validated inherited socket and its VZ metadata.
type FileHandleNetwork struct {
	fd  *os.File
	mac net.HardwareAddr
	mtu int

	closeOnce sync.Once
	closeErr  error
}

var networkSocketType = func(fd int) (int, error) {
	return unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
}

var networkSocketFamily = func(fd int) (int, error) {
	address, err := unix.Getsockname(fd)
	if err != nil {
		return 0, err
	}
	switch address.(type) {
	case *unix.SockaddrUnix:
		return unix.AF_UNIX, nil
	default:
		return 0, nil
	}
}

// NewFileHandleNetwork validates an inherited helper attachment. The caller
// transfers ownership of fd to the returned network, including on failure.
func NewFileHandleNetwork(fd *os.File, mac string, mtu int) (*FileHandleNetwork, error) {
	closeOnError := func(err error) (*FileHandleNetwork, error) {
		if fd != nil {
			_ = fd.Close()
		}
		return nil, err
	}
	if fd == nil {
		return nil, fmt.Errorf("network attachment descriptor is nil")
	}
	typeOfSocket, err := networkSocketType(int(fd.Fd()))
	if err != nil {
		return closeOnError(fmt.Errorf("inspect network attachment socket: %w", err))
	}
	if typeOfSocket != unix.SOCK_DGRAM {
		return closeOnError(fmt.Errorf("network attachment must be an AF_UNIX SOCK_DGRAM socket"))
	}
	family, err := networkSocketFamily(int(fd.Fd()))
	if err != nil {
		return closeOnError(fmt.Errorf("inspect network attachment family: %w", err))
	}
	if family != unix.AF_UNIX {
		return closeOnError(fmt.Errorf("network attachment must be an AF_UNIX SOCK_DGRAM socket"))
	}
	address, err := net.ParseMAC(mac)
	if err != nil || len(address) != 6 {
		return closeOnError(fmt.Errorf("network attachment requires a valid 48-bit MAC address"))
	}
	if address[0]&0x01 != 0 || address[0]&0x02 == 0 {
		return closeOnError(fmt.Errorf("network attachment MAC must be locally administered and unicast"))
	}
	if mtu < 1280 || mtu > 9000 {
		return closeOnError(fmt.Errorf("network attachment MTU must be between 1280 and 9000"))
	}
	return &FileHandleNetwork{fd: fd, mac: append(net.HardwareAddr(nil), address...), mtu: mtu}, nil
}

// Close releases the inherited descriptor. It is safe to call more than once.
func (network *FileHandleNetwork) Close() error {
	if network == nil {
		return nil
	}
	network.closeOnce.Do(func() {
		if network.fd != nil {
			network.closeErr = network.fd.Close()
		}
	})
	return network.closeErr
}
