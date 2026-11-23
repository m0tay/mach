package legacy

import (
	"net"
	"testing"
)

func TestMachineMACMatchesRustContract(t *testing.T) {
	mac, err := MachineMAC("00112233-4455-6677-8899-aabbccddee0f")
	if err != nil || mac.String() != "52:54:00:12:ee:0f" {
		t.Fatalf("MAC = %v, %v", mac, err)
	}
	if _, err := MachineMAC("fixture"); err == nil {
		t.Fatal("accepted non-UUID machine ID")
	}
}

func TestFindLeasePrefersHardwareMACAndNewNameFallback(t *testing.T) {
	mac := net.HardwareAddr{0x52, 0x54, 0, 0x12, 0x0a, 0xbf}
	before := `{
ip_address=192.168.64.3
hw_address=1,52:54:0:12:a:bf
name=old-name
lease=0x64
}
{
ip_address=192.168.64.4
hw_address=1,52:54:0:12:1:2
name=fixture
lease=0x70
}`
	baseline := LeaseSnapshot(before, "fixture", mac)
	if baseline.MACExpiration != 0x64 || baseline.NameExpiration != 0x70 {
		t.Fatalf("baseline = %+v", baseline)
	}
	after := before + `
{
ip_address=192.168.64.8
hw_address=1,52:54:0:12:a:bf
name=fixture
lease=0xc8
}`
	address, ok := FindLeaseAddress(after, "fixture", mac, baseline, 0x80)
	if !ok || address.String() != "192.168.64.8" {
		t.Fatalf("MAC lease = %v, %t", address, ok)
	}

	nameOnly := `{
ip_address=192.168.64.9
hw_address=52:54:0:12:3:4
name=fixture
lease=0xd0
}`
	address, ok = FindLeaseAddress(nameOnly, "fixture", mac, baseline, 0x80)
	if !ok || address.String() != "192.168.64.9" {
		t.Fatalf("name lease = %v, %t", address, ok)
	}
}

func TestFindLeaseRejectsStaleNameAndExpiredMAC(t *testing.T) {
	mac, _ := net.ParseMAC("52:54:00:12:aa:bb")
	content := `{
ip_address=192.168.64.3
hw_address=52:54:0:12:aa:bb
name=fixture
lease=0x64
}`
	baseline := LeaseSnapshot(content, "fixture", mac)
	if address, ok := FindLeaseAddress(content, "fixture", mac, baseline, 0x80); ok {
		t.Fatalf("accepted stale lease %v", address)
	}
}
