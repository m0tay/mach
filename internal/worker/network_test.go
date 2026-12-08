package worker

import (
	"net"
	"testing"
)

func TestGuestNATMACIsStableLocalAndDistinct(t *testing.T) {
	first, err := GuestNATMAC("fixture-a")
	if err != nil {
		t.Fatal(err)
	}
	restart, err := GuestNATMAC("fixture-a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := GuestNATMAC("fixture-b")
	if err != nil {
		t.Fatal(err)
	}
	if first != restart || first == second {
		t.Fatalf("NAT MAC identities first=%q restart=%q second=%q", first, restart, second)
	}
	parsed, err := net.ParseMAC(first)
	if err != nil {
		t.Fatal(err)
	}
	if parsed[0]&0x03 != 0x02 {
		t.Fatalf("NAT MAC %q is not locally administered unicast", first)
	}
	if _, err := GuestNATMAC(""); err == nil {
		t.Fatal("empty identity accepted")
	}
}

func TestNetworkMACIsStableDistinctLocalAndUnicast(t *testing.T) {
	first := NetworkMAC("dev-v1", "fixture-a")
	if first != NetworkMAC("dev-v1", "fixture-a") {
		t.Fatal("network MAC changed for the same identity")
	}
	for _, other := range []string{NetworkMAC("dev-v2", "fixture-a"), NetworkMAC("dev-v1", "fixture-b")} {
		if first == other {
			t.Fatalf("network MAC collision: %q", first)
		}
	}
	parsed, err := net.ParseMAC(first)
	if err != nil {
		t.Fatal(err)
	}
	if parsed[0]&0x03 != 0x02 {
		t.Fatalf("network MAC %q is not locally administered unicast", first)
	}
}
