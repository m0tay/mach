package control

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
)

func (s *server) legacyEngine(ctx context.Context, name string) (*api.Engine, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	engine := &api.Engine{Name: name, Kind: "legacy", State: "not configured"}
	if !hasLegacyMachine(state.Machines, name) {
		return engine, nil
	}
	engine.State = "unavailable"
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if name == "docker" {
		descriptor, err := selectLegacyDockerMachine(s.root, state.Machines)
		if err != nil {
			engine.Diagnostic = "Legacy Docker state is preserved but not imported into Go ownership; run machctl docker import with a stopped source machine directory"
			return engine, nil
		}
		policy, present, err := readDockerPolicy(s.root)
		if err != nil {
			return nil, err
		}
		if !present {
			engine.State = "disabled"
			engine.Diagnostic = "Legacy Docker is preserved but not opted in; run machctl docker enable"
			return engine, nil
		}
		if policy.MachineID != descriptor.ID || policy.Name != descriptor.Config.Name {
			engine.Diagnostic = "Legacy Docker infrastructure changed after opt-in"
			return engine, nil
		}
		if !policy.Enabled {
			engine.State = "disabled"
			return engine, nil
		}
		path := filepath.Join(s.root, "run", "docker.sock")
		if dockerResponds(probe, path) {
			engine.State = "running"
			engine.Diagnostic = "Mach-owned Docker relay responded to /_ping"
		} else {
			switch s.workers.state(descriptor.ID) {
			case "unknown":
				engine.State = "stopped"
			case "starting", "stopping":
				engine.State = s.workers.state(descriptor.ID)
			default:
				engine.State = "unavailable"
			}
			engine.Diagnostic = "Mach-owned Docker relay is not reachable"
		}
		return engine, nil
	}

	port := state.Config.K3s.Port
	if port == 0 {
		port = 26443
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(probe, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if err == nil {
		conn.Close()
		engine.State = "reachable"
		engine.Diagnostic = "Existing Kubernetes loopback port accepted a TCP connection"
	}
	return engine, nil
}

func dockerSocketPath(root, configured string) (string, error) {
	if configured == "" {
		return filepath.Join(root, "run", "docker.sock"), nil
	}
	if configured == "~/.mach" || strings.HasPrefix(configured, "~/.mach/") {
		relative := strings.TrimPrefix(configured, "~/.mach")
		candidate := filepath.Join(root, relative)
		within, err := filepath.Rel(root, candidate)
		if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(os.PathSeparator)) {
			return "", fmt.Errorf("legacy Docker socket path escapes the controller state root")
		}
		return candidate, nil
	}
	if strings.HasPrefix(configured, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, configured[2:]), nil
	}
	if !filepath.IsAbs(configured) {
		return "", fmt.Errorf("legacy Docker socket path must be absolute")
	}
	return filepath.Clean(configured), nil
}

func hasLegacyMachine(machines []legacy.Machine, engine string) bool {
	for _, machine := range machines {
		switch machine.Config.Name {
		case "mach-system":
			return true
		case "mach-docker":
			if engine == "docker" {
				return true
			}
		case "mach-k8s", "mach-kubernetes":
			if engine == "k3s" {
				return true
			}
		}
	}
	return false
}

func dockerResponds(ctx context.Context, path string) bool {
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return false
	}
	resp, err := transport.RoundTrip(request)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 16))
	return err == nil && resp.StatusCode == http.StatusOK && string(payload) == "OK"
}
