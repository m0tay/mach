package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/networkhelper"
	"github.com/m0tay/mach/internal/worker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	machineNetworkFile   = "mach-network"
	networkHelperTimeout = 3 * time.Second
)

var dialNetworkHelper = networkhelper.Dial

type machineNetworkMarker struct {
	Name     string `json:"name"`
	Identity string `json:"identity"`
	MAC      string `json:"mac"`
	Address  string `json:"address"`
}

func networkHelperSocketPath() string {
	if socket := strings.TrimSpace(os.Getenv("MACH_NETWORK_SOCKET")); socket != "" {
		return socket
	}
	return networkhelper.DefaultSocketPath(os.Getuid())
}

func boundedNetworkContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, networkHelperTimeout)
}

func openNetworkHelper(ctx context.Context) (*networkhelper.Client, networkhelper.HelloInfo, []networkhelper.Network, error) {
	callCtx, cancel := boundedNetworkContext(ctx)
	defer cancel()
	client, err := dialNetworkHelper(callCtx, networkHelperSocketPath())
	if err != nil {
		return nil, networkhelper.HelloInfo{}, nil, err
	}
	hello, err := client.Hello(callCtx)
	if err != nil {
		_ = client.Close()
		return nil, networkhelper.HelloInfo{}, nil, err
	}
	networks, err := client.ListNetworks(callCtx)
	if err != nil {
		_ = client.Close()
		return nil, networkhelper.HelloInfo{}, nil, err
	}
	return client, hello, networks, nil
}

func helperNetwork(ctx context.Context, name string) (networkhelper.Network, error) {
	client, _, networks, err := openNetworkHelper(ctx)
	if client != nil {
		defer client.Close()
	}
	if err != nil {
		return networkhelper.Network{}, err
	}
	for _, network := range networks {
		if network.Name == name {
			if !network.Healthy {
				return networkhelper.Network{}, fmt.Errorf("network helper reports %q unhealthy", name)
			}
			return network, nil
		}
	}
	return networkhelper.Network{}, status.Errorf(codes.FailedPrecondition,
		"named network %q is not configured; configure programs.mach.networking in nix-darwin, then run 'sudo darwin-rebuild switch'", name)
}

func readMachineNetwork(directory string) (*machineNetworkMarker, error) {
	data, _, err := readRegular(filepath.Join(directory, machineNetworkFile))
	if err != nil {
		return nil, err
	}
	var marker machineNetworkMarker
	if err := json.Unmarshal(data, &marker); err != nil {
		return nil, fmt.Errorf("parse %s: %w", machineNetworkFile, err)
	}
	if strings.TrimSpace(marker.Name) == "" || strings.TrimSpace(marker.Identity) == "" {
		return nil, errors.New("network marker is missing its name or identity")
	}
	mac, err := net.ParseMAC(marker.MAC)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac[0]&2 == 0 {
		return nil, errors.New("network marker has an invalid locally administered unicast MAC")
	}
	if marker.Address != "" {
		prefix, err := netip.ParsePrefix(marker.Address)
		if err != nil || !prefix.Addr().Is4() {
			return nil, errors.New("network marker has an invalid IPv4 address")
		}
	}
	return &marker, nil
}

func writeMachineNetwork(directory string, marker machineNetworkMarker) error {
	data, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(directory, machineNetworkFile), append(data, '\n'), 0o600)
}

func allocateMachineNetwork(state legacy.State, network networkhelper.Network, machineID, directory string) (machineNetworkMarker, error) {
	mac := worker.NetworkMAC(network.Identity, machineID)
	marker := machineNetworkMarker{Name: network.Name, Identity: network.Identity, MAC: mac}
	if network.Mode == "bridged" {
		return marker, writeMachineNetwork(directory, marker)
	}
	occupied := make(map[netip.Addr]struct{})
	entries, err := os.ReadDir(state.Config.MachinesDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return marker, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		other, err := readMachineNetwork(filepath.Join(state.Config.MachinesDir, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return marker, err
		}
		if other.Identity != network.Identity || other.Address == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(other.Address)
		if err != nil {
			return marker, fmt.Errorf("parse address in %s: %w", machineNetworkFile, err)
		}
		occupied[prefix.Addr()] = struct{}{}
	}
	for address := network.PoolStart; address.IsValid() && address.Compare(network.PoolEnd) <= 0; address = address.Next() {
		if _, ok := occupied[address]; ok {
			continue
		}
		marker.Address = netip.PrefixFrom(address, network.CIDR.Bits()).String()
		return marker, writeMachineNetwork(directory, marker)
	}
	return marker, status.Errorf(codes.ResourceExhausted, "network %q has no free addresses in its static pool", network.Name)
}

func networkMarkerForMachine(directory string) (*machineNetworkMarker, error) {
	marker, err := readMachineNetwork(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return marker, err
}

func networkAttachmentForMachine(s *server, machine legacy.Machine, ip string) *api.NetworkAttachment {
	marker, err := networkMarkerForMachine(machine.Directory)
	if err != nil || marker == nil {
		return nil
	}
	state := "stopped"
	s.networkMu.Lock()
	orphaned := s.orphanedNetworks != nil && s.orphanedNetworks[machine.ID]
	s.networkMu.Unlock()
	if orphaned {
		state = "orphaned"
	}
	if runtimeState, _ := s.workers.snapshot(machine.ID); runtimeState == "running" || runtimeState == "starting" || runtimeState == "stopping" {
		state = "attached"
		if s.workers.networkDegraded(machine.ID) {
			state = "degraded"
		}
	}
	address := marker.Address
	if address == "" {
		address = ip
	}
	return &api.NetworkAttachment{Name: marker.Name, Identity: marker.Identity, MacAddress: marker.MAC, Address: address, State: state}
}

func (s *server) setNetworkOrphaned(machineID string, orphaned bool) {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	if s.orphanedNetworks == nil {
		s.orphanedNetworks = make(map[string]bool)
	}
	if orphaned {
		s.orphanedNetworks[machineID] = true
	} else {
		delete(s.orphanedNetworks, machineID)
	}
}

func helperStatus(socket string, hello networkhelper.HelloInfo, err error) *api.HelperStatus {
	status := &api.HelperStatus{Socket: socket}
	if err != nil {
		status.Message = err.Error()
		return status
	}
	status.Available = true
	status.Version = strconv.FormatUint(uint64(hello.Major), 10) + "." + strconv.FormatUint(uint64(hello.Minor), 10)
	status.Generation = hello.Generation
	return status
}

func networkDefinitionProto(s *server, state legacy.State, network networkhelper.Network) *api.NetworkDefinition {
	definition := &api.NetworkDefinition{Name: network.Name, Identity: network.Identity, Mode: network.Mode,
		BridgeInterface: network.BridgeInterface, Mtu: uint32(network.MTU), Healthy: network.Healthy}
	if network.CIDR.IsValid() {
		definition.Cidr = network.CIDR.String()
		definition.Gateway = network.Gateway.String()
		definition.DhcpStart = network.DHCPStart.String()
		definition.DhcpEnd = network.DHCPEnd.String()
		definition.PoolStart = network.PoolStart.String()
		definition.PoolEnd = network.PoolEnd.String()
	}
	for _, machine := range state.Machines {
		marker, err := networkMarkerForMachine(machine.Directory)
		if err == nil && marker != nil && marker.Identity == network.Identity {
			definition.Machines = append(definition.Machines, s.snapshot(state.Config, machine))
		}
	}
	return definition
}

func (s *server) ListNetworks(ctx context.Context, _ *api.ListNetworksRequest) (*api.ListNetworksResponse, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	client, hello, networks, helperErr := openNetworkHelper(ctx)
	if client != nil {
		_ = client.Close()
	}
	response := &api.ListNetworksResponse{Helper: helperStatus(networkHelperSocketPath(), hello, helperErr)}
	if helperErr != nil {
		return response, nil
	}
	for _, network := range networks {
		response.Networks = append(response.Networks, networkDefinitionProto(s, state, network))
	}
	return response, nil
}

func (s *server) GetNetwork(ctx context.Context, req *api.GetNetworkRequest) (*api.GetNetworkResponse, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	client, hello, networks, helperErr := openNetworkHelper(ctx)
	if client != nil {
		_ = client.Close()
	}
	response := &api.GetNetworkResponse{Helper: helperStatus(networkHelperSocketPath(), hello, helperErr)}
	if helperErr != nil {
		return response, nil
	}
	for _, network := range networks {
		if network.Name == req.GetName() {
			response.Network = networkDefinitionProto(s, state, network)
			return response, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "network %q not found", req.GetName())
}
