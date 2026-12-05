package worker

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const (
	preparedAgentStartupTimeout = 45 * time.Second
	managedAgentStartupTimeout  = 3 * time.Minute
	// AgentStartupTimeoutExitCode lets the controller distinguish a guest that
	// never exposed its agent from VM configuration and process failures.
	AgentStartupTimeoutExitCode = 75
)

var ErrAgentStartupTimeout = errors.New("guest agent startup timed out")

func IsAgentStartupTimeout(err error) bool {
	return errors.Is(err, ErrAgentStartupTimeout)
}

type bootOptions struct {
	expectedAgent         string
	listener              net.Listener
	network               *networkOptions
	natMAC                string
	writable              bool
	persistentEFI         bool
	shareUsers            bool
	rosetta               bool
	seedPath              string
	consolePath           string // guest serial console log; empty disables capture
	agentStartupTimeout   time.Duration
	recordCloneCapability bool
}

func (options bootOptions) startupTimeout() time.Duration {
	if options.agentStartupTimeout > 0 {
		return options.agentStartupTimeout
	}
	return preparedAgentStartupTimeout
}

// ValidateConfiguration checks an EFI VM with a read-only raw disk.
func ValidateConfiguration(disk, cpuArg, memoryArg string) error {
	return withDiskOptions(disk, cpuArg, memoryArg, validateConfiguration)
}

// BootSmoke starts and stops an EFI VM using a read-only raw disk attachment.
func BootSmoke(ctx context.Context, disk, cpuArg, memoryArg string) error {
	return withDiskOptions(disk, cpuArg, memoryArg, func(path string, cpus, memory uint64) error {
		return bootSmoke(ctx, path, cpus, memory, bootOptions{})
	})
}

// CheckGuestAgent boots a test VM and verifies its agent identity over Virtio.
func CheckGuestAgent(ctx context.Context, disk, cpuArg, memoryArg, machineID string) error {
	if machineID == "" {
		return fmt.Errorf("expected guest machine ID must not be empty")
	}
	return withDiskOptions(disk, cpuArg, memoryArg, func(path string, cpus, memory uint64) error {
		return bootSmoke(ctx, path, cpus, memory, bootOptions{expectedAgent: machineID})
	})
}

// ServeGuestAgent boots a fixture and relays its agent to a local listener.
func ServeGuestAgent(ctx context.Context, listener net.Listener, disk, cpuArg, memoryArg, machineID string, writable, shareUsers, rosetta bool, subnet, guestIP string, sharedNetwork bool, forwards []string, natMAC string, recordCloneCapability bool) error {
	if machineID == "" {
		return fmt.Errorf("expected guest machine ID must not be empty")
	}
	return withDiskOptions(disk, cpuArg, memoryArg, func(path string, cpus, memory uint64) error {
		options := bootOptions{expectedAgent: machineID, listener: listener, writable: writable, shareUsers: shareUsers, rosetta: rosetta, persistentEFI: writable, natMAC: natMAC, recordCloneCapability: recordCloneCapability}
		if natMAC != "" && (subnet != "" || guestIP != "") {
			return errors.New("NAT and vmnet attachments are mutually exclusive")
		}
		if recordCloneCapability {
			// Only Go-managed machines own their directory; legacy and
			// fixture disks are left untouched.
			options.consolePath = filepath.Join(filepath.Dir(path), ConsoleLogName)
		}
		if writable {
			options.agentStartupTimeout = managedAgentStartupTimeout
		}
		if subnet != "" || guestIP != "" {
			network, err := managedNetwork(subnet, guestIP, machineID)
			if err != nil {
				return err
			}
			network.shared = sharedNetwork
			network.forwards, err = parsePortForwards(forwards)
			if err != nil {
				return err
			}
			options.network = &network
		}
		return bootSmoke(ctx, path, cpus, memory, options)
	})
}

func withDiskOptions(disk, cpuArg, memoryArg string, use func(string, uint64, uint64) error) error {
	cpus, err := strconv.ParseUint(cpuArg, 10, 32)
	if err != nil || cpus == 0 {
		return fmt.Errorf("CPU count must be a positive integer")
	}
	memoryMiB, err := strconv.ParseUint(memoryArg, 10, 64)
	if err != nil || memoryMiB == 0 || memoryMiB > math.MaxUint64>>20 {
		return fmt.Errorf("memory MiB must be positive and fit in a 64-bit byte count")
	}
	path, err := filepath.Abs(disk)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect VM disk: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size()%512 != 0 {
		return fmt.Errorf("VM disk must be a nonempty regular file aligned to 512 bytes")
	}
	return use(path, cpus, memoryMiB<<20)
}
