// Package portfwd discovers Docker published ports and routes *.mach.local
// HTTP hosts to them.
package portfwd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
)

const maxBody = 8 << 20

// Route is one Docker container reachable through published TCP host ports.
type Route struct {
	Name, ImageRepo, ComposeService, ComposeProject string
	Ports                                           []uint16 // published TCP host ports, Docker order, deduplicated, nonzero
}

type container struct {
	Names  []string
	Image  string
	Labels map[string]string
	Ports  []struct {
		PublicPort int
		Type       string
	}
}

// ParseContainers decodes a Docker Engine GET /containers/json body.
func ParseContainers(body []byte) ([]Route, error) {
	var cs []container
	if err := json.Unmarshal(body, &cs); err != nil {
		return nil, fmt.Errorf("decode docker containers: %w", err)
	}
	var routes []Route
	for _, c := range cs {
		if len(c.Names) == 0 {
			continue
		}
		name := strings.TrimPrefix(c.Names[0], "/")
		if name == "" || strings.HasPrefix(name, "k8s_") ||
			strings.HasPrefix(c.Image, "rancher/mirrored-pause") || strings.Contains(c.Image, "/pause") {
			continue
		}
		_, pod := c.Labels["io.kubernetes.pod.name"]
		_, typ := c.Labels["io.kubernetes.docker.type"]
		_, kind := c.Labels["io.cri-containerd.kind"]
		if pod || typ || kind {
			continue
		}
		var ports []uint16
		for _, p := range c.Ports {
			if (p.Type == "" || p.Type == "tcp") && p.PublicPort >= 1 && p.PublicPort <= 65535 &&
				!slices.Contains(ports, uint16(p.PublicPort)) {
				ports = append(ports, uint16(p.PublicPort))
			}
		}
		if len(ports) == 0 {
			continue
		}
		routes = append(routes, Route{
			Name:           name,
			ImageRepo:      imageRepo(c.Image),
			ComposeService: c.Labels["com.docker.compose.service"],
			ComposeProject: c.Labels["com.docker.compose.project"],
			Ports:          ports,
		})
	}
	return routes, nil
}

func imageRepo(image string) string {
	slash := strings.LastIndex(image, "/")
	if colon := strings.Index(image[slash+1:], ":"); colon >= 0 {
		image = image[:slash+1+colon]
	}
	return strings.ToLower(image[strings.LastIndex(image, "/")+1:])
}

// PublishedPorts returns the sorted, deduplicated union of all route ports.
func PublishedPorts(routes []Route) []uint16 {
	var ports []uint16
	for _, r := range routes {
		ports = append(ports, r.Ports...)
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

func hostName(host string) (string, bool) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if len(host) < 11 || !strings.EqualFold(host[len(host)-11:], ".mach.local") {
		return "", false
	}
	host = host[:len(host)-11]
	return host, host != ""
}

func singleLabel(name string) bool {
	return name != "" && !strings.Contains(name, ".")
}

func composeLabel(name string) bool {
	parts := strings.Split(name, ".")
	return len(parts) == 2 && parts[0] != "" && parts[1] != ""
}

// Match returns the exact route selected by a *.mach.local identity.
// Only a service.project name may contain multiple labels.
func Match(host string, routes []Route) (Route, bool) {
	name, ok := hostName(host)
	if !ok {
		return Route{}, false
	}
	for _, r := range routes {
		if len(r.Ports) == 0 {
			continue
		}
		if (singleLabel(name) && strings.EqualFold(r.Name, name)) ||
			(r.ComposeService != "" && r.ComposeProject != "" &&
				((composeLabel(name) && strings.EqualFold(r.ComposeService+"."+r.ComposeProject, name)) ||
					(singleLabel(name) && strings.EqualFold(r.ComposeProject+"-"+r.ComposeService, name)))) ||
			(singleLabel(name) && r.ImageRepo != "" && strings.EqualFold(r.ImageRepo, name)) {
			return r, true
		}
	}
	return Route{}, false
}

// Lookup returns the first port of the route that an HTTP Host header value selects.
// Only *.mach.local hosts match, so DNS-rebinding hosts never reach a container.
func Lookup(host string, routes []Route) (uint16, bool) {
	if _, ok := hostName(host); !ok {
		return 0, false
	}
	if route, ok := Match(host, routes); ok {
		return route.Ports[0], true
	}
	if len(routes) == 1 {
		if len(routes[0].Ports) == 0 {
			return 0, false
		}
		return routes[0].Ports[0], true
	}
	return 0, false
}

// FetchContainers queries GET /containers/json over the Docker Unix socket.
func FetchContainers(ctx context.Context, socket string) ([]Route, error) {
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/json", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query docker: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("docker containers: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("read docker response: %w", err)
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("docker response exceeds %d bytes", maxBody)
	}
	return ParseContainers(body)
}
