package worker

import (
	"context"
	"fmt"
	"net/netip"
)

type networkOptions struct {
	subnet      [4]byte
	reservation [4]byte
}

func parseNetwork(subnet, guestIP string) (networkOptions, error) {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsPrivate() ||
		prefix.Bits() != 24 || prefix != prefix.Masked() {
		return networkOptions{}, fmt.Errorf("vmnet smoke subnet must be a private IPv4 /24 network")
	}
	address, err := netip.ParseAddr(guestIP)
	if err != nil || !prefix.Contains(address) {
		return networkOptions{}, fmt.Errorf("guest IPv4 reservation must be within the vmnet subnet")
	}
	ip := address.As4()
	if ip[3] < 2 || ip[3] == 255 {
		return networkOptions{}, fmt.Errorf("guest IPv4 reservation cannot use the network, host, or broadcast address")
	}
	return networkOptions{subnet: prefix.Addr().As4(), reservation: ip}, nil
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
