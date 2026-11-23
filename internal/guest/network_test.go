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
