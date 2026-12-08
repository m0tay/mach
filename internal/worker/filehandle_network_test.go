package worker

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func datagramFile(t *testing.T) *os.File {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(pair[1]) })
	return os.NewFile(uintptr(pair[0]), "network")
}

func TestNewFileHandleNetworkValidation(t *testing.T) {
	for _, tc := range []struct {
		name, mac string
		mtu       int
		want      string
	}{
		{"bad mac", "02:00:00:00:00:01:02", 1500, "48-bit MAC"},
		{"multicast", "03:00:00:00:00:01", 1500, "locally administered"},
		{"global", "00:00:00:00:00:01", 1500, "locally administered"},
		{"small mtu", "02:00:00:00:00:01", 1279, "MTU"},
		{"large mtu", "02:00:00:00:00:01", 9001, "MTU"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fd := datagramFile(t)
			_, err := NewFileHandleNetwork(fd, tc.mac, tc.mtu)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if _, statErr := fd.Stat(); statErr == nil {
				t.Fatal("validation failure did not close descriptor")
			}
		})
	}
}

func TestNewFileHandleNetworkRejectsNonDatagramAndCloses(t *testing.T) {
	reader, _, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	_, err = NewFileHandleNetwork(reader, "02:00:00:00:00:01", 1500)
	if err == nil {
		t.Fatalf("error = %v", err)
	}
	if _, statErr := reader.Stat(); statErr == nil {
		t.Fatal("invalid descriptor was not closed")
	}
}

func TestNewFileHandleNetworkRejectsNonUnixDatagram(t *testing.T) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fd), "network")
	_, err = NewFileHandleNetwork(file, "02:00:00:00:00:01", 1500)
	if err == nil {
		t.Fatal("accepted an AF_INET datagram socket")
	}
	if _, statErr := file.Stat(); statErr == nil {
		t.Fatal("invalid descriptor was not closed")
	}
}

func TestNewFileHandleNetworkValidAndCloseIdempotent(t *testing.T) {
	network, err := NewFileHandleNetwork(datagramFile(t), "02:00:00:00:00:01", 9000)
	if err != nil {
		t.Fatal(err)
	}
	if network.mtu != 9000 || network.mac.String() != "02:00:00:00:00:01" {
		t.Fatalf("network = %+v", network)
	}
	if err := network.Close(); err != nil {
		t.Fatal(err)
	}
	if err := network.Close(); err != nil {
		t.Fatal(err)
	}
}
