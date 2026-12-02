package control

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestControllerPeerAllowsOnlyLocalOrDarwinLaunchd(t *testing.T) {
	const local = 501
	if !peerAllowed(local, local, false) || peerAllowed(local+1, local, true) {
		t.Fatal("peer ownership check accepted the wrong user")
	}
	if got := peerAllowed(0, local, true); got != (runtime.GOOS == "darwin") {
		t.Fatalf("launchd root peer allowed = %v on %s", got, runtime.GOOS)
	}
	if peerAllowed(0, local, false) {
		t.Fatal("server-side peer check accepted root")
	}
}

func TestLocalListenerReclaimsOnlyStaleSockets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local.sock")
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	old.SetUnlinkOnClose(false)
	if other, err := listenLocal(path); err == nil {
		other.Close()
		t.Fatal("replaced a live listener")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	replacement, err := listenLocal(path)
	if err != nil {
		t.Fatalf("cannot reclaim stale socket: %v", err)
	}
	if err := replacement.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if other, err := listenLocal(path); err == nil {
		other.Close()
		t.Fatal("replaced a regular file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatalf("existing regular file changed: %q, %v", data, err)
	}
}

func TestConcurrentLocalListenersKeepOneOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local.sock")
	results := make(chan net.Listener, 2)
	for range 2 {
		go func() {
			listener, _ := listenLocal(path)
			results <- listener
		}()
	}
	var owners int
	for range 2 {
		if listener := <-results; listener != nil {
			defer listener.Close()
			owners++
		}
	}
	if owners != 1 {
		t.Fatalf("got %d socket owners, want one", owners)
	}
}
