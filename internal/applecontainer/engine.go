package applecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

const executable = "/usr/local/bin/container"

type Snapshot struct {
	Version    string
	State      string
	Compatible bool
	Diagnostic string
	Clusters   []Cluster
}

type Cluster struct {
	ID     string `json:"id"`
	Status struct {
		State string `json:"state"`
	} `json:"status"`
}

func Inspect(ctx context.Context, includeClusters bool) (Snapshot, error) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return Snapshot{}, ErrUnavailable
	}
	if _, err := os.Stat(executable); errors.Is(err, os.ErrNotExist) {
		return Snapshot{State: "not installed"}, nil
	} else if err != nil {
		return Snapshot{}, err
	}
	return inspectEngine(ctx, runContainer, includeClusters)
}

func inspectEngine(ctx context.Context, run func(context.Context, ...string) ([]byte, error), includeClusters bool) (Snapshot, error) {
	pinned, err := readDependency()
	if err != nil {
		return Snapshot{}, err
	}
	versionOutput, err := run(ctx, "system", "version", "--format", "json")
	if err != nil {
		return Snapshot{}, err
	}
	var versions []struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(versionOutput, &versions); err != nil {
		return Snapshot{}, fmt.Errorf("decode Apple container version: %w", err)
	}
	var snapshot Snapshot
	for _, value := range versions {
		if value.AppName == "container" && value.Version != "" {
			snapshot.Version = strings.TrimPrefix(value.Version, "v")
			break
		}
	}
	if snapshot.Version == "" {
		return Snapshot{}, errors.New("Apple container version response has no CLI version")
	}
	if snapshot.Version != pinned.MinimumVersion {
		snapshot.State = "unverified version"
		snapshot.Diagnostic = fmt.Sprintf("Mach currently validates Apple container %s", pinned.MinimumVersion)
		return snapshot, nil
	}
	snapshot.Compatible = true
	statusOutput, statusErr := run(ctx, "system", "status", "--format", "json")
	var state struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(statusOutput, &state); err != nil {
		if statusErr != nil {
			return Snapshot{}, statusErr
		}
		return Snapshot{}, fmt.Errorf("decode Apple container status: %w", err)
	}
	switch state.Status {
	case "running":
		if statusErr != nil {
			return Snapshot{}, statusErr
		}
		snapshot.State = "running"
	case "unregistered", "not running":
		snapshot.State = "stopped"
		snapshot.Diagnostic = state.Status
	default:
		return Snapshot{}, fmt.Errorf("unknown Apple container status %q", state.Status)
	}
	if includeClusters && snapshot.State == "running" {
		output, err := run(ctx, "cluster", "list", "--format", "json")
		if err != nil {
			return Snapshot{}, err
		}
		if err := json.Unmarshal(output, &snapshot.Clusters); err != nil {
			return Snapshot{}, fmt.Errorf("decode Apple container clusters: %w", err)
		}
	}
	return snapshot, nil
}

func SetRunning(ctx context.Context, wantRunning bool) (Snapshot, error) {
	current, err := Inspect(ctx, false)
	if err != nil {
		return Snapshot{}, err
	}
	if !current.Compatible || (current.State == "running") == wantRunning {
		return current, nil
	}
	args := []string{"system", "stop"}
	if wantRunning {
		args = []string{"system", "start", "--enable-kernel-install", "--timeout", "45"}
	}
	if _, err := runContainer(ctx, args...); err != nil {
		return Snapshot{}, err
	}
	return Inspect(ctx, false)
}

func runContainer(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, executable, args...)
	out, err := command.Output()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if failure, ok := err.(*exec.ExitError); ok {
		return out, fmt.Errorf("container %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(failure.Stderr)))
	}
	return out, err
}
