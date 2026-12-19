package guest

import (
	"net"
	"slices"
	"testing"
)

func TestGlobalIPv4Addresses(t *testing.T) {
	addresses := []net.Addr{
		&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
		&net.IPNet{IP: net.ParseIP("169.254.1.2"), Mask: net.CIDRMask(16, 32)},
		&net.IPNet{IP: net.ParseIP("192.168.64.8"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("10.0.0.4"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("192.168.64.8"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("2001:db8::1"), Mask: net.CIDRMask(64, 128)},
	}
	if got := globalIPv4Addresses(addresses); !slices.Equal(got, []string{"10.0.0.4", "192.168.64.8"}) {
		t.Fatalf("global IPv4 addresses = %v", got)
	}
	if got := prioritizeAddress([]string{"10.0.0.4", "172.17.0.1", "192.168.64.8"}, "192.168.64.8"); !slices.Equal(got, []string{"192.168.64.8", "10.0.0.4", "172.17.0.1"}) {
		t.Fatalf("prioritized IPv4 addresses = %v", got)
	}
}

func TestNICAddressesIgnoreContainerBridges(t *testing.T) {
	cidr := func(s string) net.Addr {
		ip, network, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		network.IP = ip
		return network
	}
	byInterface := map[string][]net.Addr{
		"lo":       {cidr("127.0.0.1/8")},
		"enp0s1":   {cidr("192.168.64.214/24")},
		"docker0":  {cidr("172.17.0.1/16")},
		"cni0":     {cidr("10.42.0.1/24")},
		"vethabcd": {cidr("169.254.1.1/16")},
	}
	nic := func(name string) bool { return name == "enp0s1" }
	if got := globalIPv4Addresses(nicAddresses(byInterface, nic)); !slices.Equal(got, []string{"192.168.64.214"}) {
		t.Fatalf("addresses = %v, want only the NIC", got)
	}
	byInterface["enp0s1"] = nil
	if got := globalIPv4Addresses(nicAddresses(byInterface, nic)); len(got) != 0 {
		t.Fatalf("NIC without an address reported %v, want nothing so the host retries", got)
	}
	none := func(string) bool { return false }
	if got := globalIPv4Addresses(nicAddresses(byInterface, none)); len(got) != 2 {
		t.Fatalf("fallback addresses = %v, want every global address without sysfs", got)
	}
}
