package worker

import (
	"crypto/sha256"
	"fmt"
	"net"
	"strings"
)

// GuestNATMAC returns a stable, locally administered unicast MAC for a
// managed VM attached to Virtualization.framework's default NAT network.
func GuestNATMAC(id string) (string, error) {
	if strings.TrimSpace(id) == "" || len(id) > 128 {
		return "", fmt.Errorf("managed VM identity must contain between 1 and 128 characters")
	}
	digest := sha256.Sum256([]byte("mach-nat\x00" + id))
	return macString(digest), nil
}

// NetworkMAC returns a stable, locally administered unicast MAC for a named
// network attachment.
func NetworkMAC(identity, machineID string) string {
	digest := sha256.Sum256([]byte("mach-network\x00" + identity + "\x00" + machineID))
	return macString(digest)
}

func macString(digest [32]byte) string {
	mac := [6]byte(digest[:6])
	mac[0] = mac[0]&0xfe | 0x02
	return net.HardwareAddr(mac[:]).String()
}
