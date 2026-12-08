package control

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/networkhelper"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type n3bIface struct {
	done    chan struct{}
	once    sync.Once
	readErr error
}

func (i *n3bIface) Read([]byte) (int, error) {
	if i.readErr != nil {
		return 0, i.readErr
	}
	<-i.done
	return 0, io.EOF
}

func (i *n3bIface) Write(frame []byte) (int, error) { return len(frame), nil }

func (i *n3bIface) Close() error {
	i.once.Do(func() { close(i.done) })
	return nil
}

func n3bNetwork(name, identity string) networkhelper.Network {
	return networkhelper.Network{
		Name: name, Identity: identity, Mode: "shared", CIDR: netip.MustParsePrefix("192.168.106.0/24"),
		Gateway: netip.MustParseAddr("192.168.106.1"), DHCPStart: netip.MustParseAddr("192.168.106.2"),
		DHCPEnd: netip.MustParseAddr("192.168.106.99"), PoolStart: netip.MustParseAddr("192.168.106.100"),
		PoolEnd: netip.MustParseAddr("192.168.106.102"), MTU: 1500, Healthy: true,
	}
}

func n3bStartHelper(t *testing.T, networks []networkhelper.Network, unhealthy map[string]bool) string {
	t.Helper()
	directory, err := os.MkdirTemp("/private/tmp", "n3")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(directory, "control.sock")
	starter := func(network networkhelper.Network) (networkhelper.Iface, error) {
		iface := &n3bIface{done: make(chan struct{})}
		if unhealthy[network.Name] {
			iface.readErr = errors.New("fake interface failed")
		}
		return iface, nil
	}
	helper, err := networkhelper.NewServer(networkhelper.Config{
		Version: 1, UID: os.Getuid(), Socket: socket, Networks: networks,
	}, starter)
	if err != nil {
		_ = os.RemoveAll(directory)
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = helper.ListenAndServe(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = helper.Close()
		_ = os.RemoveAll(directory)
	})
	n3bWaitForHelper(t, socket)
	t.Setenv("MACH_NETWORK_SOCKET", socket)
	return socket
}

func n3bWaitForHelper(t *testing.T, socket string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		client, err := networkhelper.Dial(ctx, socket)
		cancel()
		if err == nil {
			_ = client.Close()
			return
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	t.Fatalf("network helper did not create %s", socket)
}

func n3bWaitForHealth(t *testing.T, socket, name string, healthy bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		client, err := networkhelper.Dial(ctx, socket)
		if err == nil {
			networks, listErr := client.ListNetworks(ctx)
			_ = client.Close()
			cancel()
			if listErr == nil {
				for _, network := range networks {
					if network.Name == name && network.Healthy == healthy {
						return
					}
				}
			}
		} else {
			cancel()
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	t.Fatalf("network %q did not reach healthy=%v", name, healthy)
}

func n3bMarker(t *testing.T, directory string, marker machineNetworkMarker) {
	t.Helper()
	if err := writeMachineNetwork(directory, marker); err != nil {
		t.Fatal(err)
	}
}

func n3bHermetic(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MACH_HOME", filepath.Join(home, "mach"))
}

func n3bFixtureMachine(t *testing.T, s *server, name string) *api.Machine {
	t.Helper()
	image := filepath.Join(s.root, name+".raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: name, Distro: "debian", Image: image}); err != nil {
		t.Fatal(err)
	}
	response, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return response.GetMachine()
}

func n3bManagedSeams(t *testing.T) {
	t.Helper()
	oldAgent, oldBuilder := machineBundledGuestAgent, seedImageBuilder
	machineBundledGuestAgent = func() ([]byte, error) { return []byte("agent"), nil }
	seedImageBuilder = func(_ context.Context, seed, _ string) error {
		return os.WriteFile(seed, make([]byte, 512), 0o600)
	}
	t.Cleanup(func() {
		machineBundledGuestAgent = oldAgent
		seedImageBuilder = oldBuilder
	})
}

func n3bManagedMachine(t *testing.T, name string) (*server, *api.Machine, string) {
	t.Helper()
	n3bHermetic(t)
	n3bManagedSeams(t)
	root := t.TempDir()
	s := &server{root: root, nativeWorkers: true, fixtureWorkers: true}
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: name, Distro: "debian", Image: image}); err != nil {
		t.Fatal(err)
	}
	response, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	machine := response.GetMachine()
	directory := filepath.Join(root, "machines", name)
	if err := os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(machine.GetId()), 0o600); err != nil {
		t.Fatal(err)
	}
	return s, machine, directory
}

func TestN3bAllocateMachineNetwork(t *testing.T) {
	root := t.TempDir()
	machines := filepath.Join(root, "machines")
	if err := os.MkdirAll(filepath.Join(machines, "occupied"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(machines, "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	network := n3bNetwork("dev", "dev-v1")
	n3bMarker(t, filepath.Join(machines, "occupied"), machineNetworkMarker{Name: network.Name, Identity: network.Identity, MAC: "02:00:00:00:00:01", Address: "192.168.106.100/24"})
	n3bMarker(t, filepath.Join(machines, "other"), machineNetworkMarker{Name: "other", Identity: "other-v1", MAC: "02:00:00:00:00:02", Address: "192.168.106.101/24"})

	target := filepath.Join(machines, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	marker, err := allocateMachineNetwork(legacy.State{Config: legacy.Config{MachinesDir: machines}}, network, "target-id", target)
	if err != nil || marker.Address != "192.168.106.101/24" {
		t.Fatalf("lowest free allocation = %+v, %v", marker, err)
	}

	second := filepath.Join(machines, "second")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	marker, err = allocateMachineNetwork(legacy.State{Config: legacy.Config{MachinesDir: machines}}, network, "second-id", second)
	if err != nil || marker.Address != "192.168.106.102/24" {
		t.Fatalf("occupied allocation = %+v, %v", marker, err)
	}
	third := filepath.Join(machines, "third")
	if err := os.Mkdir(third, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := allocateMachineNetwork(legacy.State{Config: legacy.Config{MachinesDir: machines}}, network, "third-id", third); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("exhaustion error = %v", err)
	}

	bridged := filepath.Join(machines, "bridged")
	if err := os.Mkdir(bridged, 0o700); err != nil {
		t.Fatal(err)
	}
	bridgedNetwork := networkhelper.Network{Name: "lan", Identity: "lan-v1", Mode: "bridged", BridgeInterface: "en0", MTU: 1500, Healthy: true}
	bridgedMarker, err := allocateMachineNetwork(legacy.State{Config: legacy.Config{MachinesDir: machines}}, bridgedNetwork, "bridged-id", bridged)
	if err != nil || bridgedMarker.Address != "" {
		t.Fatalf("bridged allocation = %+v, %v", bridgedMarker, err)
	}
}

func TestN3bMachineNetworkMarkerValidation(t *testing.T) {
	for name, data := range map[string]string{
		"bad-json":     "{",
		"bad-mac":      `{"name":"dev","identity":"dev-v1","mac":"01:00:00:00:00:01"}`,
		"bad-address":  `{"name":"dev","identity":"dev-v1","mac":"02:00:00:00:00:01","address":"not-an-ip"}`,
		"missing-name": `{"identity":"dev-v1","mac":"02:00:00:00:00:01"}`,
	} {
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.WriteFile(filepath.Join(directory, machineNetworkFile), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := readMachineNetwork(directory); err == nil {
				t.Fatalf("invalid marker %q was accepted", name)
			}
		})
	}
}

func TestN3bNetworkAttachmentStates(t *testing.T) {
	directory := t.TempDir()
	n3bMarker(t, directory, machineNetworkMarker{Name: "dev", Identity: "dev-v1", MAC: "02:00:00:00:00:01", Address: "192.168.106.100/24"})
	machine := legacy.Machine{ID: "n3b-machine", Directory: directory}
	s := &server{workers: workerRegistry{byID: map[string]*managedWorker{}}}
	if got := networkAttachmentForMachine(s, machine, ""); got == nil || got.GetState() != "stopped" {
		t.Fatalf("stopped attachment = %+v", got)
	}
	s.workers.byID[machine.ID] = &managedWorker{}
	if got := networkAttachmentForMachine(s, machine, ""); got == nil || got.GetState() != "attached" {
		t.Fatalf("attached attachment = %+v", got)
	}
	s.workers.byID[machine.ID].networkDegraded = true
	if got := networkAttachmentForMachine(s, machine, ""); got == nil || got.GetState() != "degraded" {
		t.Fatalf("degraded attachment = %+v", got)
	}
	delete(s.workers.byID, machine.ID)
	s.setNetworkOrphaned(machine.ID, true)
	if got := networkAttachmentForMachine(s, machine, "192.168.106.200"); got == nil || got.GetState() != "orphaned" {
		t.Fatalf("orphaned attachment = %+v", got)
	}
}

func TestN3bListAndGetNetworks(t *testing.T) {
	n3bHermetic(t)
	root := t.TempDir()
	s := &server{root: root}
	one := n3bFixtureMachine(t, s, "one")
	two := n3bFixtureMachine(t, s, "two")
	n3bMarker(t, filepath.Join(root, "machines", one.GetName()), machineNetworkMarker{Name: "dev", Identity: "dev-v1", MAC: "02:00:00:00:00:01", Address: "192.168.106.100/24"})
	n3bMarker(t, filepath.Join(root, "machines", two.GetName()), machineNetworkMarker{Name: "dev", Identity: "other-v1", MAC: "02:00:00:00:00:02", Address: "192.168.106.101/24"})

	downSocket := filepath.Join(t.TempDir(), "missing.sock")
	t.Setenv("MACH_NETWORK_SOCKET", downSocket)
	down, err := s.ListNetworks(t.Context(), &api.ListNetworksRequest{})
	if err != nil || down.GetHelper().GetAvailable() || len(down.GetNetworks()) != 0 {
		t.Fatalf("helper-down list = %+v, %v", down, err)
	}
	downGet, err := s.GetNetwork(t.Context(), &api.GetNetworkRequest{Name: "dev"})
	if err != nil || downGet.GetHelper().GetAvailable() || downGet.GetNetwork() != nil {
		t.Fatalf("helper-down get = %+v, %v", downGet, err)
	}

	network := n3bNetwork("dev", "dev-v1")
	socket := n3bStartHelper(t, []networkhelper.Network{network}, nil)
	list, err := s.ListNetworks(t.Context(), &api.ListNetworksRequest{})
	if err != nil || !list.GetHelper().GetAvailable() || len(list.GetNetworks()) != 1 {
		t.Fatalf("helper list = %+v, %v", list, err)
	}
	if len(list.GetNetworks()[0].GetMachines()) != 1 || list.GetNetworks()[0].GetMachines()[0].GetName() != one.GetName() {
		t.Fatalf("machines were not filtered by identity: %+v", list.GetNetworks()[0].GetMachines())
	}
	got, err := s.GetNetwork(t.Context(), &api.GetNetworkRequest{Name: "dev"})
	if err != nil || got.GetNetwork().GetIdentity() != "dev-v1" {
		t.Fatalf("get network = %+v, %v", got, err)
	}
	if _, err := s.GetNetwork(t.Context(), &api.GetNetworkRequest{Name: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown network error = %v", err)
	}
	if socket == "" {
		t.Fatal("helper socket was empty")
	}
}

func TestN3bCreateMachineNamedNetwork(t *testing.T) {
	n3bHermetic(t)
	n3bManagedSeams(t)

	t.Run("unknown", func(t *testing.T) {
		root := t.TempDir()
		s := &server{root: root, nativeWorkers: true}
		n3bStartHelper(t, []networkhelper.Network{n3bNetwork("dev", "dev-v1")}, nil)
		_, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "unknown", Distro: "debian", Network: "missing"})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("unknown network error = %v", err)
		}
	})
	t.Run("helper-down", func(t *testing.T) {
		s := &server{root: t.TempDir(), nativeWorkers: true}
		t.Setenv("MACH_NETWORK_SOCKET", filepath.Join(t.TempDir(), "missing.sock"))
		_, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "down", Distro: "debian", Network: "dev"})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("helper-down error = %v", err)
		}
	})
	t.Run("isolated-conflict", func(t *testing.T) {
		s := &server{root: t.TempDir(), nativeWorkers: true}
		_, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "isolated", Distro: "debian", Network: "dev", Isolated: true})
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("isolated conflict = %v", err)
		}
	})
	t.Run("success", func(t *testing.T) {
		root := t.TempDir()
		cache := filepath.Join(root, "cache")
		if err := os.MkdirAll(cache, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cache, cloudImages["debian"].Filename), make([]byte, 512), 0o600); err != nil {
			t.Fatal(err)
		}
		network := n3bNetwork("dev", "dev-v1")
		n3bStartHelper(t, []networkhelper.Network{network}, nil)
		s := &server{root: root, nativeWorkers: true}
		response, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "named", Distro: "debian", Network: "dev"})
		if err != nil {
			t.Fatal(err)
		}
		if response.GetOperation().GetResource() != "named" {
			t.Fatalf("create response = %+v", response)
		}
		marker, err := readMachineNetwork(filepath.Join(root, "machines", "named"))
		if err != nil {
			t.Fatal(err)
		}
		if marker.Name != network.Name || marker.Identity != network.Identity || marker.Address != "192.168.106.100/24" || marker.MAC == "" {
			t.Fatalf("written marker = %+v", marker)
		}
	})
}

func TestN3bNamedSeedRendering(t *testing.T) {
	network := n3bNetwork("dev", "dev-v1")
	static := agentNamedNetworkConfig("02:00:00:00:00:01", &network, "192.168.106.100/24")
	for _, want := range []string{"dhcp4: false", "192.168.106.100/24", "gateway4: \"192.168.106.1\"", "nameservers:", "192.168.106.1"} {
		if !strings.Contains(static, want) {
			t.Errorf("static seed lacks %q:\n%s", want, static)
		}
	}
	if strings.Contains(static, "dhcp-identifier") {
		t.Fatal("static seed contains a DHCP identifier")
	}
	bridged := networkhelper.Network{Mode: "bridged"}
	dhcp := agentNamedNetworkConfig("02:00:00:00:00:01", &bridged, "")
	if !strings.Contains(dhcp, "dhcp4: true") || !strings.Contains(dhcp, "dhcp-identifier: mac") {
		t.Fatalf("bridged seed = %s", dhcp)
	}
}

func TestN3bStartWorkerNamedNetworkFailures(t *testing.T) {
	for name, test := range map[string]struct {
		network      networkhelper.Network
		marker       machineNetworkMarker
		unhealthy    bool
		orphanedWant bool
	}{
		"orphaned-identity": {
			network:      n3bNetwork("dev", "dev-v1"),
			marker:       machineNetworkMarker{Name: "dev", Identity: "old-v1", MAC: "02:00:00:00:00:01", Address: "192.168.106.100/24"},
			orphanedWant: true,
		},
		"unhealthy": {
			network:   n3bNetwork("dev", "dev-v1"),
			marker:    machineNetworkMarker{Name: "dev", Identity: "dev-v1", MAC: "02:00:00:00:00:02", Address: "192.168.106.101/24"},
			unhealthy: true,
		},
		"mode-address-mismatch": {
			network:      networkhelper.Network{Name: "dev", Identity: "dev-v1", Mode: "bridged", BridgeInterface: "en0", MTU: 1500, Healthy: true},
			marker:       machineNetworkMarker{Name: "dev", Identity: "dev-v1", MAC: "02:00:00:00:00:03", Address: "192.168.106.102/24"},
			orphanedWant: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, machine, directory := n3bManagedMachine(t, "vm")
			n3bMarker(t, directory, test.marker)
			unhealthy := map[string]bool{}
			if test.unhealthy {
				unhealthy["dev"] = true
			}
			socket := n3bStartHelper(t, []networkhelper.Network{test.network}, unhealthy)
			if test.unhealthy {
				n3bWaitForHealth(t, socket, "dev", false)
			}
			var client *networkhelper.Client
			oldDial := dialNetworkHelper
			dialNetworkHelper = func(ctx context.Context, path string) (*networkhelper.Client, error) {
				var err error
				client, err = networkhelper.Dial(ctx, path)
				return client, err
			}
			t.Cleanup(func() { dialNetworkHelper = oldDial })
			_, err := s.startWorkerMode(t.Context(), machine, false)
			if status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("start error = %v", err)
			}
			if client == nil {
				t.Fatal("named-network start did not open helper client")
			}
			if _, probeErr := client.Hello(t.Context()); probeErr == nil {
				t.Fatal("helper client remained open after start failure")
			}
			if got := s.orphanedNetworks[machine.GetId()]; got != test.orphanedWant {
				t.Fatalf("orphaned state = %v, want %v", got, test.orphanedWant)
			}
		})
	}
}

func TestN3bStartWorkerClosesAttachedFDOnLaterFailure(t *testing.T) {
	s, machine, directory := n3bManagedMachine(t, "vm")
	n3bMarker(t, directory, machineNetworkMarker{Name: "dev", Identity: "dev-v1", MAC: "02:00:00:00:00:01", Address: "192.168.106.100/24"})
	socket := n3bStartHelper(t, []networkhelper.Network{n3bNetwork("dev", "dev-v1")}, nil)
	if err := os.Mkdir(filepath.Join(directory, hostShareMarker), 0o700); err != nil {
		t.Fatal(err)
	}
	var client *networkhelper.Client
	oldDial := dialNetworkHelper
	dialNetworkHelper = func(ctx context.Context, path string) (*networkhelper.Client, error) {
		var err error
		client, err = networkhelper.Dial(ctx, path)
		return client, err
	}
	t.Cleanup(func() { dialNetworkHelper = oldDial })
	if _, err := s.startWorkerMode(t.Context(), machine, false); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("start error = %v", err)
	}
	if client == nil {
		t.Fatal("named-network start did not open helper client")
	}
	if _, err := client.Hello(t.Context()); err == nil {
		t.Fatal("helper client remained open after later start failure")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		probe, err := networkhelper.Dial(t.Context(), socket)
		if err == nil {
			statuses, statusErr := probe.Status(t.Context(), "dev")
			_ = probe.Close()
			if statusErr == nil && len(statuses) == 1 && statuses[0].Attachments == 0 {
				return
			}
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	t.Fatal("named-network attachment fd remained attached after start failure")
}

func TestN3bRestoreNamedNetworkWhenHelperDown(t *testing.T) {
	n3bHermetic(t)
	s := &server{root: t.TempDir()}
	machine := n3bFixtureMachine(t, s, "restore")
	n3bMarker(t, filepath.Join(s.root, "machines", machine.GetName()), machineNetworkMarker{
		Name: "dev", Identity: "dev-v1", MAC: "02:00:00:00:00:01", Address: "192.168.106.100/24",
	})
	t.Setenv("MACH_NETWORK_SOCKET", filepath.Join(t.TempDir(), "missing.sock"))
	oldStart := restoreStartMachine
	called := false
	restoreStartMachine = func(context.Context, *server, *api.Machine) error {
		called = true
		return nil
	}
	t.Cleanup(func() { restoreStartMachine = oldStart })
	err := restoreNamedMachine(t.Context(), s, machine)
	if err == nil || !strings.Contains(err.Error(), "unavailable during restore") || called {
		t.Fatalf("restore result = %v, called=%v", err, called)
	}
}
