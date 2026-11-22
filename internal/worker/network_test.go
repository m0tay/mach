package worker

import "testing"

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
	if err != nil || restart != first {
		t.Fatalf("reservation changed on restart: %+v %v", restart, err)
	}
	second, err := managedNetwork("192.168.76.0/24", "192.168.76.28", "fixture-b")
	if err != nil || second.mac == first.mac || first.mac[0]&3 != 2 {
		t.Fatalf("expected distinct locally administered unicast MACs: %x %x, %v", first.mac, second.mac, err)
	}
}
