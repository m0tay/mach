package worker

import (
	"net"
	"testing"
)

func TestNetworkSmokeReservation(t *testing.T) {
	config, err := parseNetwork("192.168.75.0/24", "192.168.75.28")
	if err != nil || config.subnet != [4]byte{192, 168, 75, 0} || config.reservation != [4]byte{192, 168, 75, 28} {
		t.Fatalf("network config: %+v, %v", config, err)
	}
	for _, tc := range []struct{ subnet, address string }{
		{"192.168.75.1/24", "192.168.75.28"},
		{"192.168.75.0/25", "192.168.75.28"},
		{"203.0.113.0/24", "203.0.113.28"},
		{"192.168.75.0/24", "192.168.75.0"},
		{"192.168.75.0/24", "192.168.75.1"},
		{"192.168.75.0/24", "192.168.75.255"},
		{"192.168.75.0/24", "192.168.76.28"},
	} {
		if _, err := parseNetwork(tc.subnet, tc.address); err == nil {
			t.Errorf("accepted invalid reservation: %+v", tc)
		}
	}
}

func TestManagedGuestMACStableAndLocal(t *testing.T) {
	first, err := managedNetwork("192.168.75.0/24", "192.168.75.28", "fixture-a")
	if err != nil {
		t.Fatal(err)
	}
	restart, err := managedNetwork("192.168.75.0/24", "192.168.75.28", "fixture-a")
	if err != nil || restart.mac != first.mac || restart.reservation != first.reservation || restart.subnet != first.subnet {
		t.Fatalf("reservation changed on restart: %+v %v", restart, err)
	}
	second, err := managedNetwork("192.168.76.0/24", "192.168.76.28", "fixture-b")
	if err != nil || second.mac == first.mac || first.mac[0]&3 != 2 {
		t.Fatalf("expected distinct locally administered unicast MACs: %x %x, %v", first.mac, second.mac, err)
	}
}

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

func TestParseNativePortForwards(t *testing.T) {
	rules, err := parsePortForwards([]string{"18080:8080/tcp", "18080:53/udp"})
	if err != nil || len(rules) != 2 || rules[0] != (portForward{protocol: 6, hostPort: 18080, guestPort: 8080}) ||
		rules[1] != (portForward{protocol: 17, hostPort: 18080, guestPort: 53}) {
		t.Fatalf("rule parsing: %+v, %v", rules, err)
	}
	for _, specs := range [][]string{
		{"0:53/udp"}, {"70000:53/udp"}, {"8080:80"}, {"8080:80/sctp"},
		{"8080:80/tcp", "8080:81/tcp"},
	} {
		if err := ValidatePortForwards(specs); err == nil {
			t.Errorf("accepted invalid forwarding rules %q", specs)
		}
	}
}
