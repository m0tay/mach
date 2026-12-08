package networkhelper

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"reflect"
	"strings"
)

// Config is the immutable, Nix-rendered helper configuration.
type Config struct {
	Version  int
	UID      int
	Socket   string
	Networks []Network
}

type configJSON struct {
	Version  int           `json:"version"`
	UID      int           `json:"uid"`
	Socket   string        `json:"socket"`
	Networks []networkJSON `json:"networks"`
}

type networkJSON struct {
	Name            string       `json:"name"`
	Identity        string       `json:"identity"`
	Mode            string       `json:"mode"`
	CIDR            string       `json:"cidr"`
	Gateway         string       `json:"gateway"`
	DHCP            addressRange `json:"dhcp"`
	Pool            addressRange `json:"pool"`
	BridgeInterface string       `json:"interface"`
	MTU             int          `json:"mtu"`
}

type addressRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// configStat is a seam for ownership and mode tests.
var configStat = os.Stat

// SetConfigStatForTests replaces the config stat operation and returns a restore function.
func SetConfigStatForTests(stat func(string) (os.FileInfo, error)) func() {
	old := configStat
	configStat = stat
	return func() { configStat = old }
}

// LoadConfig reads and validates a root-owned, non-writable configuration.
func LoadConfig(path string) (Config, error) {
	info, err := configStat(path)
	if err != nil {
		return Config{}, fmt.Errorf("stat network config: %w", err)
	}
	if info.Mode()&0o022 != 0 {
		return Config{}, errors.New("network config is group/world-writable")
	}
	if !rootOwned(info) {
		return Config{}, errors.New("network config is not root-owned")
	}
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open network config: %w", err)
	}
	defer f.Close()
	var raw configJSON
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("decode network config: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err == nil {
		return Config{}, errors.New("network config has trailing data")
	} else if !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("network config has trailing data: %w", err)
	}
	return configFromJSON(raw)
}

// ParseConfig validates JSON supplied by tests or callers that already own the bytes.
func ParseConfig(data []byte) (Config, error) {
	var raw configJSON
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("decode network config: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err == nil || !errors.Is(err, io.EOF) {
		return Config{}, errors.New("network config has trailing data")
	}
	return configFromJSON(raw)
}

func configFromJSON(raw configJSON) (Config, error) {
	if raw.Version != 1 {
		return Config{}, fmt.Errorf("unsupported network config version %d", raw.Version)
	}
	if raw.UID < 0 {
		return Config{}, errors.New("network config uid must be non-negative")
	}
	if strings.TrimSpace(raw.Socket) == "" {
		return Config{}, errors.New("network config socket is required")
	}
	if len(raw.Networks) == 0 {
		return Config{}, errors.New("network config must declare a network")
	}
	c := Config{Version: raw.Version, UID: raw.UID, Socket: raw.Socket, Networks: make([]Network, 0, len(raw.Networks))}
	seenNames := make(map[string]bool, len(raw.Networks))
	seenIDs := make(map[string]bool, len(raw.Networks))
	for i, item := range raw.Networks {
		n, err := parseNetworkJSON(item)
		if err != nil {
			return Config{}, fmt.Errorf("network %d: %w", i, err)
		}
		if seenNames[n.Name] {
			return Config{}, fmt.Errorf("duplicate network name %q", n.Name)
		}
		if seenIDs[n.Identity] {
			return Config{}, fmt.Errorf("duplicate network identity %q", n.Identity)
		}
		seenNames[n.Name], seenIDs[n.Identity] = true, true
		for _, old := range c.Networks {
			if n.CIDR.IsValid() && old.CIDR.IsValid() && n.CIDR.Overlaps(old.CIDR) {
				return Config{}, fmt.Errorf("network %q overlaps network %q", n.Name, old.Name)
			}
		}
		c.Networks = append(c.Networks, n)
	}
	return c, nil
}

func parseNetworkJSON(raw networkJSON) (Network, error) {
	if strings.TrimSpace(raw.Name) == "" || strings.TrimSpace(raw.Identity) == "" {
		return Network{}, errors.New("name and identity are required")
	}
	if raw.Mode != "shared" && raw.Mode != "host" && raw.Mode != "bridged" {
		return Network{}, fmt.Errorf("invalid mode %q", raw.Mode)
	}
	mtu := raw.MTU
	if mtu == 0 {
		mtu = 1500
	}
	if mtu < 1280 || mtu > 9000 {
		return Network{}, errors.New("mtu must be between 1280 and 9000")
	}
	if raw.Mode == "bridged" {
		if strings.TrimSpace(raw.BridgeInterface) == "" {
			return Network{}, errors.New("bridged network requires interface")
		}
		if raw.CIDR != "" || raw.Gateway != "" || raw.DHCP.Start != "" || raw.DHCP.End != "" || raw.Pool.Start != "" || raw.Pool.End != "" {
			return Network{}, errors.New("bridged network cannot declare CIDR, gateway, DHCP, or pool")
		}
		return Network{Name: raw.Name, Identity: raw.Identity, Mode: raw.Mode, BridgeInterface: raw.BridgeInterface, MTU: mtu, Healthy: true}, nil
	}
	if raw.BridgeInterface != "" {
		return Network{}, errors.New("only bridged networks may declare interface")
	}
	prefix, err := netip.ParsePrefix(raw.CIDR)
	if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() {
		return Network{}, errors.New("CIDR must be a masked IPv4 prefix")
	}
	gw, err := netip.ParseAddr(raw.Gateway)
	if err != nil || !prefix.Contains(gw) || !gw.Is4() || gw == prefix.Addr() || gw == lastAddr(prefix) {
		return Network{}, errors.New("gateway must be a usable address inside CIDR")
	}
	dhcpStart, dhcpEnd, err := parseRange(raw.DHCP)
	if err != nil || !prefix.Contains(dhcpStart) || !prefix.Contains(dhcpEnd) || dhcpStart.Compare(dhcpEnd) > 0 {
		return Network{}, errors.New("DHCP range must be ordered and inside CIDR")
	}
	poolStart, poolEnd, err := parseRange(raw.Pool)
	if err != nil || !prefix.Contains(poolStart) || !prefix.Contains(poolEnd) || poolStart.Compare(poolEnd) > 0 {
		return Network{}, errors.New("pool range must be ordered and inside CIDR")
	}
	if rangesOverlap(dhcpStart, dhcpEnd, poolStart, poolEnd) || inRange(gw, dhcpStart, dhcpEnd) || inRange(gw, poolStart, poolEnd) {
		return Network{}, errors.New("DHCP and pool ranges must be disjoint and exclude gateway")
	}
	if inRange(prefix.Addr(), dhcpStart, dhcpEnd) || inRange(lastAddr(prefix), dhcpStart, dhcpEnd) || inRange(prefix.Addr(), poolStart, poolEnd) || inRange(lastAddr(prefix), poolStart, poolEnd) {
		return Network{}, errors.New("DHCP and pool ranges cannot include network or broadcast address")
	}
	return Network{Name: raw.Name, Identity: raw.Identity, Mode: raw.Mode, CIDR: prefix, Gateway: gw, DHCPStart: dhcpStart, DHCPEnd: dhcpEnd, PoolStart: poolStart, PoolEnd: poolEnd, MTU: mtu, Healthy: true}, nil
}

func parseRange(r addressRange) (netip.Addr, netip.Addr, error) {
	start, err := netip.ParseAddr(r.Start)
	if err != nil {
		return netip.Addr{}, netip.Addr{}, err
	}
	end, err := netip.ParseAddr(r.End)
	return start, end, err
}

func lastAddr(prefix netip.Prefix) netip.Addr {
	a := prefix.Addr().As4()
	bits := prefix.Bits()
	for i := bits; i < 32; i++ {
		a[i/8] |= 1 << (7 - uint(i%8))
	}
	return netip.AddrFrom4(a)
}

func inRange(v, start, end netip.Addr) bool    { return v.Compare(start) >= 0 && v.Compare(end) <= 0 }
func rangesOverlap(a, b, c, d netip.Addr) bool { return a.Compare(d) <= 0 && c.Compare(b) <= 0 }

func rootOwned(info os.FileInfo) bool {
	v := reflect.ValueOf(info.Sys())
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return false
	}
	f := v.FieldByName("Uid")
	return f.IsValid() && f.Uint() == 0
}
