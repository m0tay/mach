package legacy

import (
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

type LeaseBaseline struct {
	MACExpiration  uint64
	NameExpiration uint64
}

type dhcpLease struct {
	address    netip.Addr
	expiration uint64
	name       string
	mac        string
}

func MachineMAC(machineID string) (net.HardwareAddr, error) {
	compact := strings.ReplaceAll(machineID, "-", "")
	if len(compact) != 32 {
		return nil, errors.New("machine ID must be a UUID")
	}
	value, err := hex.DecodeString(compact)
	if err != nil {
		return nil, errors.New("machine ID must be a hexadecimal UUID")
	}
	return net.HardwareAddr{0x52, 0x54, 0x00, 0x12, value[14], value[15]}, nil
}

func LeaseSnapshot(content, name string, mac net.HardwareAddr) LeaseBaseline {
	var result LeaseBaseline
	for _, lease := range parseDHCPLeases(content) {
		if sameMAC(lease.mac, mac) {
			result.MACExpiration = max(result.MACExpiration, lease.expiration)
		}
		if strings.EqualFold(lease.name, name) {
			result.NameExpiration = max(result.NameExpiration, lease.expiration)
		}
	}
	return result
}

func FindLeaseAddress(content, name string, mac net.HardwareAddr, baseline LeaseBaseline, now uint64) (netip.Addr, bool) {
	var macLease, nameLease dhcpLease
	for _, lease := range parseDHCPLeases(content) {
		if !lease.address.IsValid() || lease.expiration == 0 {
			continue
		}
		if sameMAC(lease.mac, mac) && lease.expiration >= baseline.MACExpiration &&
			(lease.expiration > now || baseline.MACExpiration == 0) && lease.expiration >= macLease.expiration {
			macLease = lease
		}
		if strings.EqualFold(lease.name, name) && lease.expiration > baseline.NameExpiration &&
			lease.expiration > now && lease.expiration >= nameLease.expiration {
			nameLease = lease
		}
	}
	if macLease.address.IsValid() {
		return macLease.address, true
	}
	if nameLease.address.IsValid() {
		return nameLease.address, true
	}
	return netip.Addr{}, false
}

func parseDHCPLeases(content string) []dhcpLease {
	var result []dhcpLease
	for _, block := range strings.Split(content, "}") {
		lease := dhcpLease{}
		for _, line := range strings.Split(block, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			switch key {
			case "ip_address":
				lease.address, _ = netip.ParseAddr(value)
			case "hw_address":
				lease.mac = value
			case "name":
				lease.name = value
			case "lease":
				if strings.HasPrefix(value, "0x") {
					lease.expiration, _ = strconv.ParseUint(value[2:], 16, 64)
				}
			}
		}
		if lease.address.IsValid() || lease.expiration != 0 || lease.mac != "" || lease.name != "" {
			result = append(result, lease)
		}
	}
	return result
}

func sameMAC(value string, expected net.HardwareAddr) bool {
	if _, address, ok := strings.Cut(value, ","); ok {
		value = address
	}
	parts := strings.Split(value, ":")
	if len(parts) != len(expected) {
		return false
	}
	for index, part := range parts {
		if len(part) < 1 || len(part) > 2 {
			return false
		}
		parsed, err := strconv.ParseUint(part, 16, 8)
		if err != nil || byte(parsed) != expected[index] {
			return false
		}
	}
	return true
}
