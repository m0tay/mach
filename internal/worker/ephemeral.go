package worker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
)

// BootEphemeralSmoke starts and stops a VM whose sole writable disk is a clone.
func BootEphemeralSmoke(ctx context.Context, disk, cpuArg, memoryArg, scratch string) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("ephemeral APFS VM workers require Apple Silicon macOS")
	}
	return withDiskOptions(disk, cpuArg, memoryArg, func(path string, cpus, memory uint64) error {
		return withEphemeralDisk(path, scratch, CloneDisk, func(clone string) error {
			return bootSmoke(ctx, clone, cpus, memory, bootOptions{writable: true})
		})
	})
}

// ServeEphemeralGuest runs the agent relay with a writable, disposable clone.
func ServeEphemeralGuest(ctx context.Context, listener net.Listener, disk, cpuArg, memoryArg, scratch, machineID, seedPath string, rosetta bool) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("ephemeral APFS VM workers require Apple Silicon macOS")
	}
	if machineID == "" {
		return errors.New("an expected template machine ID is required")
	}
	return withDiskOptions(disk, cpuArg, memoryArg, func(path string, cpus, memory uint64) error {
		return withEphemeralDisk(path, scratch, CloneDisk, func(clone string) error {
			return bootSmoke(ctx, clone, cpus, memory, bootOptions{writable: true, listener: listener, expectedAgent: machineID, seedPath: seedPath, rosetta: rosetta, agentStartupTimeout: managedAgentStartupTimeout})
		})
	})
}

func withEphemeralDisk(source, scratch string, clone func(string, string) error, use func(string) error) (result error) {
	if scratch == "" {
		return errors.New("an explicit scratch directory on the source APFS volume is required")
	}
	original, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !original.Mode().IsRegular() {
		return errors.New("ephemeral disk source must be a regular file")
	}
	dir, err := os.MkdirTemp(scratch, "mach-ephemeral-*")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			result = errors.Join(result, fmt.Errorf("remove ephemeral fixture %s: %w", dir, err))
		}
	}()
	target := filepath.Join(dir, "disk.raw")
	if err := clone(source, target); err != nil {
		return fmt.Errorf("clone ephemeral disk: %w", err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || os.SameFile(original, info) || info.Size() != original.Size() {
		return errors.New("ephemeral clone must be a distinct regular file matching the source size")
	}
	if err := os.Chmod(target, 0o600); err != nil {
		return err
	}
	return use(target)
}
