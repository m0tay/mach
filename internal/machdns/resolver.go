package machdns

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ResolverPath is the macOS per-domain resolver file for the Mach zone.
const ResolverPath = "/etc/resolver/mach.local"

// ResolverState describes the resolver file relative to a wanted address.
type ResolverState string

const (
	// ResolverAbsent means the file does not exist.
	ResolverAbsent ResolverState = "absent"
	// ResolverConfigured means the file points at the wanted address.
	ResolverConfigured ResolverState = "configured"
	// ResolverStale means the file is Mach-shaped but names another loopback
	// IPv4 address or port.
	ResolverStale ResolverState = "stale"
	// ResolverForeign means the file has other nameservers, options, or
	// content that Mach did not write.
	ResolverForeign ResolverState = "foreign"
)

// ErrForeignResolver reports a resolver file Mach did not write.
var ErrForeignResolver = errors.New("not a Mach resolver file")

// Runner runs argv with stdin. The CLI supplies one that execs /usr/bin/sudo.
type Runner func(ctx context.Context, argv []string, stdin []byte) error

// ResolverContent renders the resolver file for a loopback IPv4 host:port.
func ResolverContent(address string) ([]byte, error) {
	ip, port, err := parseResolverAddress(address)
	if err != nil {
		return nil, err
	}
	return []byte(fmt.Sprintf("nameserver %s\nport %d\n", ip, port)), nil
}

// ReadResolver classifies the resolver file at path against address. A
// missing file is ResolverAbsent.
func ReadResolver(path, address string) (ResolverState, error) {
	want, err := ResolverContent(address)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ResolverAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if bytes.Equal(canonicalResolver(data), want) {
		return ResolverConfigured, nil
	}
	if mineResolver(data) {
		return ResolverStale, nil
	}
	return ResolverForeign, nil
}

// InstallResolver writes the resolver file through run. It is a no-op when
// already configured and refuses to overwrite a foreign file.
func InstallResolver(ctx context.Context, path, address string, run Runner) error {
	content, err := ResolverContent(address)
	if err != nil {
		return err
	}
	state, err := ReadResolver(path, address)
	if err != nil {
		return err
	}
	switch state {
	case ResolverConfigured:
		return nil
	case ResolverForeign:
		return fmt.Errorf("%s: %w; refusing to overwrite", path, ErrForeignResolver)
	}
	if err := run(ctx, []string{"/usr/bin/sudo", "/bin/mkdir", "-p", filepath.Dir(path)}, nil); err != nil {
		return fmt.Errorf("create resolver directory: %w", err)
	}
	if err := run(ctx, []string{"/usr/bin/sudo", "/usr/bin/tee", path}, content); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// RemoveResolver deletes a Mach-written resolver file through run. It is a
// no-op when absent and refuses to remove a foreign file.
func RemoveResolver(ctx context.Context, path string, run Runner) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !mineResolver(data) {
		return fmt.Errorf("%s: %w; refusing to remove", path, ErrForeignResolver)
	}
	if err := run(ctx, []string{"/usr/bin/sudo", "/bin/rm", "-f", path}, nil); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

func parseResolverAddress(address string) (netip.Addr, uint16, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return netip.Addr{}, 0, fmt.Errorf("resolver address %q: %w", address, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsLoopback() {
		return netip.Addr{}, 0, fmt.Errorf("resolver address %q must be a loopback IPv4 address", address)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return netip.Addr{}, 0, fmt.Errorf("resolver address %q has an invalid port", address)
	}
	return ip, uint16(port), nil
}

// mineResolver reports whether data is exactly one loopback IPv4 nameserver
// and one port (comments and blank lines ignored).
func mineResolver(data []byte) bool {
	var haveIP, havePort bool
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 2 {
			return false
		}
		switch fields[0] {
		case "nameserver":
			a, err := netip.ParseAddr(fields[1])
			if haveIP || err != nil || !a.Is4() || !a.IsLoopback() {
				return false
			}
			haveIP = true
		case "port":
			p, err := strconv.ParseUint(fields[1], 10, 16)
			if havePort || err != nil || p == 0 {
				return false
			}
			havePort = true
		default:
			return false
		}
	}
	return haveIP && havePort
}

// canonicalResolver re-renders Mach-shaped data in ResolverContent form, or
// returns nil when data is not Mach-shaped.
func canonicalResolver(data []byte) []byte {
	if !mineResolver(data) {
		return nil
	}
	var ip string
	var port string
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "nameserver" {
			ip = f[1]
		} else if len(f) == 2 && f[0] == "port" {
			port = f[1]
		}
	}
	p, _ := strconv.ParseUint(port, 10, 16)
	return []byte(fmt.Sprintf("nameserver %s\nport %d\n", ip, p))
}
