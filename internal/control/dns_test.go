package control

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/machdns"
	"github.com/m0tay/mach/internal/portfwd"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestDNSPolicyLifecycleAndQuiescenceExemption(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "run", "menu.pid"), []byte(fmt.Sprint(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root, dnsAddress: "127.0.0.1:0"}
	if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "rosetta", Value: "false"}); status.Code(err) != codes.Aborted {
		t.Fatalf("ordinary mutation with active PID = %v", err)
	}
	for range 2 {
		if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "dns.enabled", Value: "true"}); err != nil {
			t.Fatal(err)
		}
	}
	if s.dns == nil {
		t.Fatal("enabled DNS did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := machdns.Probe(ctx, s.dns.server.Addr().String()); err != nil {
		t.Fatalf("probe enabled DNS: %v", err)
	}
	state, err := s.load()
	if err != nil || !state.Config.DNSEnabled {
		t.Fatalf("persisted enabled policy = %+v, %v", state.Config, err)
	}
	for range 2 {
		if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "dns.enabled", Value: "false"}); err != nil {
			t.Fatal(err)
		}
	}
	if s.dns != nil {
		t.Fatal("disabled DNS retained listener")
	}
}

func TestDNSPolicyRollsBackWhenListenerCannotBind(t *testing.T) {
	s := &server{root: t.TempDir(), dnsAddress: "0.0.0.0:5354"}
	_, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "dns.enabled", Value: "true"})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("unsafe bind error = %v", err)
	}
	state, loadErr := s.load()
	if loadErr != nil || state.Config.DNSEnabled || s.dns != nil {
		t.Fatalf("failed transition was not rolled back: %+v, %v", state.Config, loadErr)
	}
}

func TestDNSLookupReturnsOnlyExactRunningMachine(t *testing.T) {
	root := t.TempDir()
	machines := filepath.Join(root, "machines")
	directory := filepath.Join(machines, "debian")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("machines_dir: "+machines+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"id":"fixture","config":{"name":"debian"},"state":{"state":"Stopped"}}`
	if err := os.WriteFile(filepath.Join(directory, "machine.json"), []byte(descriptor), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	s.workers.byID = map[string]*managedWorker{
		"fixture": {ready: true, ipAddress: "192.168.64.8"},
	}
	if got, ok := s.lookupDNS("debian.mach.local."); !ok || got != netip.MustParseAddr("192.168.64.8") {
		t.Fatalf("running lookup = %v, %v", got, ok)
	}
	for _, name := range []string{"mach.local.", "nested.debian.mach.local.", "debian.docker.mach.local.", "debian.example."} {
		if got, ok := s.lookupDNS(name); ok {
			t.Fatalf("lookup %q unexpectedly returned %v", name, got)
		}
	}
	s.workers.byID["fixture"].ready = false
	if got, ok := s.lookupDNS("debian.mach.local."); ok {
		t.Fatalf("stopped lookup unexpectedly returned %v", got)
	}
}

func TestDNSConfigParsingIsStrict(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		if _, err := parseConfigSetting("dns.enabled", value); err != nil {
			t.Fatalf("parse %q: %v", value, err)
		}
	}
	for _, value := range []string{"True", "FALSE", "1", ""} {
		if _, err := parseConfigSetting("dns.enabled", value); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("parse %q = %v", value, err)
		}
	}
}

func TestDNSPolicyRollsBackWhenAddressInUse(t *testing.T) {
	occupied, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	s := &server{root: t.TempDir(), dnsAddress: occupied.LocalAddr().String()}
	if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "dns.enabled", Value: "true"}); status.Code(err) != codes.Unavailable {
		t.Fatalf("in-use bind error = %v", err)
	}
	state, loadErr := s.load()
	if loadErr != nil || state.Config.DNSEnabled || s.dns != nil {
		t.Fatalf("failed transition was not rolled back: %+v, %v", state.Config, loadErr)
	}
}

func TestDNSEnableTwiceKeepsSingleListenerAndDisableWhenStopped(t *testing.T) {
	s := &server{root: t.TempDir(), dnsAddress: "127.0.0.1:0"}
	if err := s.setDNSPolicy(t.Context(), false); err != nil {
		t.Fatalf("disable while stopped: %v", err)
	}
	if err := s.setDNSPolicy(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	first := s.dns
	if err := s.setDNSPolicy(t.Context(), true); err != nil || s.dns != first {
		t.Fatalf("second enable replaced listener: %v", err)
	}
	if err := s.setDNSPolicy(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	// Stop waits for Serve to finish, so a second Serve must report it has stopped.
	if err := first.server.Serve(t.Context()); err == nil {
		t.Fatal("stopped server served again")
	}
}

func TestDNSDisableWithCanceledContextStillSucceeds(t *testing.T) {
	s := &server{root: t.TempDir(), dnsAddress: "127.0.0.1:0"}
	if err := s.setDNSPolicy(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.setDNSPolicy(ctx, false); err != nil {
		t.Fatalf("disable with canceled ctx: %v", err)
	}
	state, err := s.load()
	if err != nil || state.Config.DNSEnabled || s.dns != nil {
		t.Fatalf("policy/listener diverged: %+v, %v", state.Config, err)
	}
}

func TestDNSLookupSkipsNonIPv4AndIsCaseInsensitive(t *testing.T) {
	root := t.TempDir()
	machines := filepath.Join(root, "machines")
	directory := filepath.Join(machines, "debian")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("machines_dir: "+machines+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"id":"fixture","config":{"name":"Debian"},"state":{"state":"Stopped"}}`
	if err := os.WriteFile(filepath.Join(directory, "machine.json"), []byte(descriptor), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	s.workers.byID = map[string]*managedWorker{"fixture": {ready: true, ipAddress: "fd00::8"}}
	if got, ok := s.lookupDNS("debian.mach.local."); ok {
		t.Fatalf("IPv6 lookup returned %v", got)
	}
	s.workers.byID["fixture"].ipAddress = "192.168.64.9"
	if _, ok := s.lookupDNS("debian.mach.local."); !ok {
		t.Fatal("machine label should match case-insensitively")
	}
}

func TestDNSLookupContainerIdentitiesAndPrecedence(t *testing.T) {
	root := t.TempDir()
	machines := filepath.Join(root, "machines")
	directory := filepath.Join(machines, "vm")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("machines_dir: "+machines+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "machine.json"), []byte(`{"id":"fixture","config":{"name":"vm"},"state":{"state":"Stopped"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	s.workers.byID = map[string]*managedWorker{"fixture": {ready: true, ipAddress: "192.168.64.8"}}
	s.portForwarding = &managedPortForwarding{routes: []portfwd.Route{{
		Name: "web", ImageRepo: "nginx", ComposeService: "app", ComposeProject: "shop", Ports: []uint16{8080},
	}}}

	for _, tc := range []struct {
		name string
		want netip.Addr
		ok   bool
	}{
		{"web.mach.local.", netip.MustParseAddr("127.0.0.1"), true},
		{"app.shop.mach.local.", netip.MustParseAddr("127.0.0.1"), true},
		{"shop-app.mach.local.", netip.MustParseAddr("127.0.0.1"), true},
		{"NGINX.MACH.LOCAL.", netip.MustParseAddr("127.0.0.1"), true},
		{"nested.web.mach.local.", netip.Addr{}, false},
		{"extra.app.shop.mach.local.", netip.Addr{}, false},
		{"unknown.mach.local.", netip.Addr{}, false},
	} {
		got, ok := s.lookupDNS(tc.name)
		if got != tc.want || ok != tc.ok {
			t.Errorf("lookupDNS(%q) = %v,%v want %v,%v", tc.name, got, ok, tc.want, tc.ok)
		}
	}

	if got, ok := s.lookupDNS("VM.MACH.LOCAL."); !ok || got != netip.MustParseAddr("192.168.64.8") {
		t.Fatalf("VM precedence lookup = %v,%v", got, ok)
	}
	s.workers.byID["fixture"].ready = false
	if got, ok := s.lookupDNS("vm.mach.local."); ok {
		t.Fatalf("stopped VM allowed container fallback: %v", got)
	}

	s.portForwarding = nil
	if got, ok := s.lookupDNS("web.mach.local."); ok {
		t.Fatalf("missing engine resolved container: %v", got)
	}
	s.portForwarding = &managedPortForwarding{}
	if got, ok := s.lookupDNS("web.mach.local."); ok {
		t.Fatalf("empty routes resolved container: %v", got)
	}
}
