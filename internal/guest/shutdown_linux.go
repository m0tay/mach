package guest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (a *Agent) Shutdown(ctx context.Context, request *api.ShutdownRequest) (*api.ShutdownResponse, error) {
	if !a.shutdownMu.TryLock() {
		return nil, status.Error(codes.Aborted, "guest shutdown request is already in progress")
	}
	defer a.shutdownMu.Unlock()
	reboot := request.GetReboot()
	if a.shutdownRequested != nil {
		if *a.shutdownRequested != reboot {
			return nil, status.Error(codes.Aborted, "a different guest shutdown action has been scheduled")
		}
		return &api.ShutdownResponse{}, nil
	}
	if err := a.requestShutdown(ctx, reboot); err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	a.shutdownRequested = &reboot
	return &api.ShutdownResponse{}, nil
}

func requestGuestShutdown(ctx context.Context, reboot bool) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("guest shutdown requires the agent to run as root")
	}
	command := "poweroff"
	if reboot {
		command = "reboot"
	}
	path := filepath.Join("/sbin", command)
	var args []string
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		path, args = systemctlPath(), []string{"--no-block", command}
	}
	// The init system schedules an orderly shutdown after the command returns.
	// Never use the force flags, since the guest must be able to flush its disk.
	if output, err := exec.CommandContext(ctx, path, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("schedule guest %s: %w: %s", command, err, output)
	}
	return nil
}

// systemctlCandidates lists systemctl locations: NixOS keeps it in the system
// profile, other distributions in /usr/bin or /bin.
var systemctlCandidates = []string{"/run/current-system/sw/bin/systemctl", "/usr/bin/systemctl", "/bin/systemctl"}

func systemctlPath() string {
	for _, candidate := range systemctlCandidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return "/usr/bin/systemctl"
}
