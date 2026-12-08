package control

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
)

type shareSeedCapture struct {
	userData      []byte
	networkConfig []byte
}

func shareOptInServer(t *testing.T) (*server, *shareSeedCapture) {
	t.Helper()
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "share-test.raw"), bytes.Repeat([]byte("x"), 512), 0o600); err != nil {
		t.Fatal(err)
	}
	previousImage, hadImage := cloudImages["share-test"]
	cloudImages["share-test"] = cloudImage{Filename: "share-test.raw"}
	t.Cleanup(func() {
		if hadImage {
			cloudImages["share-test"] = previousImage
		} else {
			delete(cloudImages, "share-test")
		}
	})
	previousAgent := machineBundledGuestAgent
	machineBundledGuestAgent = func() ([]byte, error) { return []byte("agent"), nil }
	t.Cleanup(func() { machineBundledGuestAgent = previousAgent })
	capture := &shareSeedCapture{}
	previousBuilder := seedImageBuilder
	seedImageBuilder = func(_ context.Context, seed, source string) error {
		var err error
		capture.userData, err = os.ReadFile(filepath.Join(source, "user-data"))
		if err != nil {
			return err
		}
		capture.networkConfig, err = os.ReadFile(filepath.Join(source, "network-config"))
		if err != nil {
			return err
		}
		return os.WriteFile(seed, make([]byte, 512), 0o600)
	}
	t.Cleanup(func() { seedImageBuilder = previousBuilder })
	return &server{root: root, nativeWorkers: true}, capture
}

func TestCreateMachineShareUsersIsOptIn(t *testing.T) {
	for _, test := range []struct {
		name, machineName     string
		shareUsers, isolated  bool
		wantMarker, wantMount bool
		wantNetworkIdentity   bool
	}{
		{name: "default", machineName: "default", wantNetworkIdentity: true},
		{name: "shared", machineName: "shared", shareUsers: true, wantMarker: true, wantMount: true, wantNetworkIdentity: true},
		{name: "isolated shared request", machineName: "isolated", shareUsers: true, isolated: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, capture := shareOptInServer(t)
			if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{
				Name: test.machineName, Distro: "share-test", ShareUsers: test.shareUsers, Isolated: test.isolated,
			}); err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(s.root, "machines", test.machineName)
			_, markerErr := os.Stat(filepath.Join(directory, hostShareMarker))
			if got := markerErr == nil; got != test.wantMarker {
				t.Fatalf("share marker present=%v, want %v (err=%v)", got, test.wantMarker, markerErr)
			}
			gotMount := strings.Contains(string(capture.userData), "/etc/systemd/system/Users.mount")
			if gotMount != test.wantMount {
				t.Fatalf("seed host mount present=%v, want %v", gotMount, test.wantMount)
			}
			gotNetworkIdentity := strings.Contains(string(capture.networkConfig), "dhcp-identifier: mac")
			if gotNetworkIdentity != test.wantNetworkIdentity {
				t.Fatalf("NAT network identity present=%v, want %v (%q)", gotNetworkIdentity, test.wantNetworkIdentity, capture.networkConfig)
			}
		})
	}
}

func TestEngineMachineCreateRequestSharesUsers(t *testing.T) {
	request := engineMachineCreateRequest()
	if !request.GetShareUsers() || request.GetIsolated() {
		t.Fatalf("engine create request = %+v, want sharing without isolation", request)
	}
}
