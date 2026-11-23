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
