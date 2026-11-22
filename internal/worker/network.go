package worker

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/netip"
)

type networkOptions struct {
	shared      bool
	subnet      [4]byte
	reservation [4]byte
	mac         [6]byte
}

func parseNetwork(subnet, guestIP string) (networkOptions, error) {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsPrivate() ||
		prefix.Bits() != 24 || prefix != prefix.Masked() {
		return networkOptions{}, fmt.Errorf("vmnet subnet must be a private IPv4 /24 network")
	}
	address, err := netip.ParseAddr(guestIP)
	if err != nil || !prefix.Contains(address) {
		return networkOptions{}, fmt.Errorf("guest IPv4 reservation must be within the vmnet subnet")
	}
	ip := address.As4()
	if ip[3] < 2 || ip[3] == 255 {
		return networkOptions{}, fmt.Errorf("guest IPv4 reservation cannot use the network, host, or broadcast address")
	}
	return networkOptions{subnet: prefix.Addr().As4(), reservation: ip, mac: [6]byte{0x02, 0x4d, 0x61, 0x63, 0x68, 0x01}}, nil
}

// GuestNetworkMAC validates a reservation and returns the local MAC used by a managed VM.
func GuestNetworkMAC(subnet, guestIP, id string) (string, error) {
	options, err := managedNetwork(subnet, guestIP, id)
	if err != nil {
		return "", err
	}
	return net.HardwareAddr(options.mac[:]).String(), nil
}

func managedNetwork(subnet, guestIP, id string) (networkOptions, error) {
	options, err := parseNetwork(subnet, guestIP)
	digest := sha256.Sum256([]byte(id))
	copy(options.mac[:], digest[:6])
	options.mac[0] = options.mac[0]&0xfe | 0x02
	return options, err
}

// BootNetworkSmoke starts a fixture with a private host-only vmnet attachment.
func BootNetworkSmoke(ctx context.Context, disk, cpuArg, memoryArg, subnet, guestIP string) error {
	network, err := parseNetwork(subnet, guestIP)
	if err != nil {
		return err
	}
	return withDiskOptions(disk, cpuArg, memoryArg, func(path string, cpus, memory uint64) error {
		return bootSmoke(ctx, path, cpus, memory, bootOptions{network: &network})
	})
}
