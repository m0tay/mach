package sshclient

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestU9SSHValidationAndCommandErrors(t *testing.T) {
	root := t.TempDir()
	if _, err := New(Config{StateRoot: "relative", MachineID: "m", Host: netip.MustParseAddr("192.0.2.1"), User: "u", ConnectTimeout: time.Second}); err == nil {
		t.Fatal("relative state root accepted")
	}
	for _, value := range []string{"", "-bad", strings.Repeat("x", 129)} {
		if _, err := New(Config{StateRoot: root, MachineID: value, Host: netip.MustParseAddr("192.0.2.1"), User: "u", ConnectTimeout: time.Second}); err == nil {
			t.Fatalf("machine %q accepted", value)
		}
	}
	if _, err := New(Config{StateRoot: root, MachineID: "m", Host: netip.MustParseAddr("0.0.0.0"), User: "u", ConnectTimeout: time.Second}); err == nil {
		t.Fatal("unspecified host accepted")
	}
	for _, timeout := range []time.Duration{0, 31 * time.Second} {
		if _, err := New(Config{StateRoot: root, MachineID: "m", Host: netip.MustParseAddr("192.0.2.1"), User: "u", ConnectTimeout: timeout}); err == nil {
			t.Fatal("bad timeout accepted")
		}
	}
	if _, _, err := runCommand(t.Context(), "/bin/echo", nil, nil); err != nil {
		t.Fatal(err)
	}
	client := fixtureClient(t)
	for _, mode := range []TrustMode{TrustMode(9)} {
		if _, err := client.Args(mode); err == nil {
			t.Fatal("invalid trust mode accepted")
		}
	}
	for _, args := range [][]string{nil, {"a\x00b"}} {
		if _, err := client.Run(t.Context(), TrustNew, args...); err == nil {
			t.Fatal("invalid command accepted")
		}
	}
	for _, script := range [][]byte{nil, make([]byte, 4<<20+1)} {
		if _, err := client.RunScript(t.Context(), TrustNew, script); err == nil {
			t.Fatal("invalid script accepted")
		}
	}
	if err := client.WriteFile(t.Context(), TrustNew, "/tmp/x", nil, 0o600); err == nil {
		t.Fatal("empty upload accepted")
	}
	if err := client.WriteFile(t.Context(), TrustNew, "/tmp/x", []byte("x"), 0o640); err == nil {
		t.Fatal("unsafe mode accepted")
	}
	client.run = func(context.Context, string, []string, io.Reader) ([]byte, []byte, error) {
		return nil, []byte(" detailed failure "), errors.New("exit")
	}
	if _, err := client.RunScript(t.Context(), TrustNew, []byte("x")); err == nil || !strings.Contains(err.Error(), "detailed failure") {
		t.Fatalf("stderr error=%v", err)
	}
	client.run = func(context.Context, string, []string, io.Reader) ([]byte, []byte, error) {
		return nil, nil, errors.New("exit")
	}
	if _, err := client.RunScript(t.Context(), TrustNew, []byte("x")); err == nil || !strings.Contains(err.Error(), "exit") {
		t.Fatalf("fallback error=%v", err)
	}
}
