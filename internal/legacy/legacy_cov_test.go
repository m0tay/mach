package legacy

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestU9LegacyDHCPExpiryAndMACEdges(t *testing.T) {
	mac := net.HardwareAddr{0x52, 0x54, 0, 0x12, 0xab, 0xcd}
	content := "ip_address=192.168.1.9\nhw_address=01:52:54:00:12:ab:cd\nname=vm\nlease=0x100}\n" +
		"ip_address=192.168.1.10\nhw_address=52:54:00:12:ab:cd\nname=VM\nlease=0x200}\n" +
		"ip_address=bad\nhw_address=bad\nlease=invalid}"
	base := LeaseSnapshot(content, "vm", mac)
	if base.MACExpiration != 0x200 || base.NameExpiration != 0x200 {
		t.Fatalf("baseline=%+v", base)
	}
	if got, ok := FindLeaseAddress(content, "vm", mac, LeaseBaseline{MACExpiration: 0x100}, 0x150); !ok || got != netip.MustParseAddr("192.168.1.10") {
		t.Fatalf("address=%v ok=%v", got, ok)
	}
	if _, ok := FindLeaseAddress(content, "none", mac, LeaseBaseline{MACExpiration: 0x200}, 0x300); ok {
		t.Fatal("expired lease accepted")
	}
	for _, value := range []string{"", "not-a-uuid", "00000000-0000-0000-0000-00000000000z"} {
		if _, err := MachineMAC(value); err == nil {
			t.Fatalf("machine id %q accepted", value)
		}
	}
	if _, ok := FindLeaseAddress("ip_address=192.168.1.2\nname=x\nlease=0x10}", "x", mac, LeaseBaseline{MACExpiration: 1}, 20); ok {
		t.Fatal("expired name lease accepted")
	}
}

func TestU9LegacyLoadFailuresAndDefaults(t *testing.T) {
	root := t.TempDir()
	state, err := Load(root)
	if err != nil || state.Config.DataDir != root {
		t.Fatalf("empty load=%+v err=%v", state, err)
	}
	if err := os.Mkdir(filepath.Join(root, "machines"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("data_dir: /tmp/outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil {
		t.Fatal("outside config accepted")
	}
	root = t.TempDir()
	machines := filepath.Join(root, "machines")
	if err := os.Mkdir(machines, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(machines, "bad"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machines, "bad", "machine.yaml"), []byte("id: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, err := Load(root); err != nil || len(state.Machines) != 0 || len(state.Broken) != 1 || state.Broken[0].Name != "bad" {
		t.Fatalf("incomplete machine must be reported as broken: %+v, %v", state, err)
	}
	if !(Machine{Config: MachineConfig{Name: "mach-system"}}).IsSystem() || !(Machine{Config: MachineConfig{System: true}}).IsSystem() {
		t.Fatal("system detection failed")
	}
}
