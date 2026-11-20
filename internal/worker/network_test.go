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
