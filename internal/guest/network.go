package guest

import (
	"net"
	"net/netip"
	"slices"
)

func globalIPv4Addresses(addresses []net.Addr) []string {
	unique := make(map[netip.Addr]struct{})
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr().Unmap()
		if ip.Is4() && ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			unique[ip] = struct{}{}
		}
	}
	result := make([]string, 0, len(unique))
	for address := range unique {
		result = append(result, address.String())
	}
	slices.Sort(result)
	return result
}

func prioritizeAddress(addresses []string, preferred string) []string {
	index := slices.Index(addresses, preferred)
	if index <= 0 {
		return addresses
	}
	result := slices.Clone(addresses)
	copy(result[1:index+1], result[:index])
	result[0] = preferred
	return result
}

// nicAddresses keeps the addresses of interfaces backed by a device: the
// VM's own NICs. Bridges and virtual links (docker0, br-*, cni0, veth*,
// tailscale0) have no device, and their addresses are not the VM's host
// address. While a NIC exists but has no address yet (DHCP, or a networkd
// restart) it reports nothing, so the controller retries instead of keeping
// a bridge address. Only a guest without any device-backed interface (no
// sysfs) falls back to every address.
func nicAddresses(byInterface map[string][]net.Addr, hasDevice func(string) bool) []net.Addr {
	var nic, all []net.Addr
	hasNIC := false
	for name, addresses := range byInterface {
		all = append(all, addresses...)
		if hasDevice(name) {
			hasNIC = true
			nic = append(nic, addresses...)
		}
	}
	if hasNIC {
		return nic
	}
	return all
}
