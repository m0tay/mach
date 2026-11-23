package worker

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

type networkOptions struct {
	shared      bool
	forwards    []portForward
	subnet      [4]byte
	reservation [4]byte
	mac         [6]byte
}

type portForward struct {
	protocol  uint8
	hostPort  uint16
	guestPort uint16
}

// ValidatePortForwards applies the same rules used by the native worker.
func ValidatePortForwards(specs []string) error {
	_, err := parsePortForwards(specs)
	return err
}

func parsePortForwards(specs []string) ([]portForward, error) {
	if len(specs) > 32 {
		return nil, fmt.Errorf("at most 32 vmnet forwarding rules are supported")
	}
	forwards := make([]portForward, 0, len(specs))
	used := make(map[[2]uint16]bool, len(specs))
	for _, spec := range specs {
		ports, protocol, _ := strings.Cut(spec, "/")
		host, guest, _ := strings.Cut(ports, ":")
		hostPort, hostErr := strconv.ParseUint(host, 10, 16)
		guestPort, guestErr := strconv.ParseUint(guest, 10, 16)
		if hostErr != nil || guestErr != nil || hostPort == 0 || guestPort == 0 || (protocol != "tcp" && protocol != "udp") {
			return nil, fmt.Errorf("invalid vmnet rule %q: expected HOST_PORT:GUEST_PORT/tcp or /udp", spec)
		}
		number := uint8(6)
		if protocol == "udp" {
			number = 17
		}
		key := [2]uint16{uint16(number), uint16(hostPort)}
		if used[key] {
			return nil, fmt.Errorf("duplicate vmnet external port %d/%s", hostPort, protocol)
		}
		used[key] = true
		forwards = append(forwards, portForward{protocol: number, hostPort: uint16(hostPort), guestPort: uint16(guestPort)})
	}
	return forwards, nil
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

// GuestNATMAC returns a stable, locally administered unicast MAC for a
// managed VM attached to Virtualization.framework's default NAT network.
func GuestNATMAC(id string) (string, error) {
	if strings.TrimSpace(id) == "" || len(id) > 128 {
		return "", fmt.Errorf("managed VM identity must contain between 1 and 128 characters")
	}
	digest := sha256.Sum256([]byte("mach-nat\x00" + id))
	mac := [6]byte(digest[:6])
	mac[0] = mac[0]&0xfe | 0x02
	return net.HardwareAddr(mac[:]).String(), nil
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
