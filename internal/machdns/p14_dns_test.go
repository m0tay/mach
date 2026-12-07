package machdns

import (
	"context"
	"net/netip"
	"testing"
)

func TestP14DNSValidationAndProbe(t *testing.T) {
	for _, name := range []string{"", " x", "x ", ".", "a\x00b", "é.example"} {
		if _, err := NormalizeFQDN(name); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if _, err := New("mach.local", nil); err == nil {
		t.Fatal("nil lookup accepted")
	}
	if _, err := NewMap("mach.local", map[string]netip.Addr{"other.local": netip.MustParseAddr("1.2.3.4")}); err == nil {
		t.Fatal("foreign record accepted")
	}
	if _, err := NewMap("mach.local", map[string]netip.Addr{"x.mach.local": netip.MustParseAddr("::1")}); err == nil {
		t.Fatal("IPv6 record accepted")
	}
	if err := Probe(context.Background(), "bad-address"); err == nil {
		t.Fatal("bad probe address accepted")
	}
	if _, err := (*Handler)(nil).HandleMessage(make([]byte, 12)); err == nil {
		t.Fatal("nil handler accepted")
	}
	if _, err := (&Handler{lookup: func(string) (netip.Addr, bool) { return netip.Addr{}, false }}).HandleMessage(make([]byte, 11)); err == nil {
		t.Fatal("short message accepted")
	}
	if (*Server)(nil).Addr() != nil {
		t.Fatal("nil server has address")
	}
	if err := (*Server)(nil).Serve(context.Background()); err == nil {
		t.Fatal("nil server served")
	}
	if err := (*Server)(nil).Close(); err != nil {
		t.Fatal(err)
	}
}
