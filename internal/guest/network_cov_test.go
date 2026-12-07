package guest

import (
	"net"
	"slices"
	"testing"
)

func TestU9GuestNetworkAddressEdges(t *testing.T) {
	if got := globalIPv4Addresses(nil); len(got) != 0 {
		t.Fatalf("nil addresses=%v", got)
	}
	addresses := []net.Addr{&net.IPNet{IP: net.ParseIP("0.0.0.0"), Mask: net.CIDRMask(0, 32)}, &net.IPNet{IP: net.ParseIP("172.16.0.1"), Mask: net.CIDRMask(16, 32)}}
	if got := globalIPv4Addresses(addresses); !slices.Equal(got, []string{"172.16.0.1"}) {
		t.Fatalf("addresses=%v", got)
	}
	if got := prioritizeAddress([]string{"a", "b"}, "missing"); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("unchanged=%v", got)
	}
}
