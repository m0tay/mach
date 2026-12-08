package worker

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// These two symbols keep the pre-network API building until the controller's
// phase-3 vmnet state is removed. No worker boot path uses them.
func ValidatePortForwards(specs []string) error {
	if len(specs) > 32 {
		return fmt.Errorf("at most 32 vmnet forwarding rules are supported")
	}
	used := make(map[[2]uint16]bool, len(specs))
	for _, spec := range specs {
		ports, protocol, _ := strings.Cut(spec, "/")
		host, guest, _ := strings.Cut(ports, ":")
		hostPort, hostErr := strconv.ParseUint(host, 10, 16)
		guestPort, guestErr := strconv.ParseUint(guest, 10, 16)
		if hostErr != nil || guestErr != nil || hostPort == 0 || guestPort == 0 || (protocol != "tcp" && protocol != "udp") {
			return fmt.Errorf("invalid vmnet rule %q: expected HOST_PORT:GUEST_PORT/tcp or /udp", spec)
		}
		proto := uint16(6)
		if protocol == "udp" {
			proto = 17
		}
		key := [2]uint16{proto, uint16(hostPort)}
		if used[key] {
			return fmt.Errorf("duplicate vmnet external port %d/%s", hostPort, protocol)
		}
		used[key] = true
	}
	return nil
}

func GuestNetworkMAC(subnet, guestIP, id string) (string, error) {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsPrivate() || prefix.Bits() != 24 || prefix != prefix.Masked() {
		return "", fmt.Errorf("vmnet subnet must be a private IPv4 /24 network")
	}
	address, err := netip.ParseAddr(guestIP)
	if err != nil || !prefix.Contains(address) {
		return "", fmt.Errorf("guest IPv4 reservation must be within the vmnet subnet")
	}
	ip := address.As4()
	if ip[3] < 2 || ip[3] == 255 {
		return "", fmt.Errorf("guest IPv4 reservation cannot use the network, host, or broadcast address")
	}
	return NetworkMAC("legacy-vmnet\x00"+subnet+"\x00"+guestIP, id), nil
}
