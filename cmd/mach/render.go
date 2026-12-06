package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/m0tay/mach/internal/control"
	"github.com/m0tay/mach/internal/dockercontext"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/worker"
	"google.golang.org/grpc"
)

const kubeContextName = "mach"

// table writes a header and rows aligned in columns. Empty cells become "-".
func table(out io.Writer, header []string, rows [][]string) error {
	w := tabwriter.NewWriter(out, 0, 8, 3, ' ', 0)
	write := func(cells []string) {
		for i, cell := range cells {
			if cell == "" {
				cell = "-"
			}
			if i == len(cells)-1 {
				fmt.Fprintln(w, cell)
			} else {
				fmt.Fprint(w, cell+"\t")
			}
		}
	}
	write(header)
	for _, row := range rows {
		write(row)
	}
	return w.Flush()
}

type field struct{ key, value string }

// block writes aligned "key: value" lines. Empty values are skipped.
func block(out io.Writer, fields ...field) error {
	width := 0
	for _, f := range fields {
		if f.value != "" && len(f.key) > width {
			width = len(f.key)
		}
	}
	for _, f := range fields {
		if f.value == "" {
			continue
		}
		if _, err := fmt.Fprintf(out, "%-*s %s\n", width+1, f.key+":", f.value); err != nil {
			return err
		}
	}
	return nil
}

// humanBytes formats a byte count with binary units: 2 GiB, 512 MiB, 1.5 GiB.
func humanBytes(n uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value, unit := float64(n), 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	text := strconv.FormatFloat(value, 'f', 1, 64)
	return strings.TrimSuffix(text, ".0") + " " + units[unit]
}

func humanMiB(mib uint64) string { return humanBytes(mib << 20) }
func humanGiB(gib uint64) string { return humanBytes(gib << 30) }

// humanDuration formats an elapsed time as 3d4h, 5h12m, 7m3s, or 42s.
func humanDuration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd%dh", d/(24*time.Hour), d%(24*time.Hour)/time.Hour)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%dm", d/time.Hour, d%time.Hour/time.Minute)
	case d >= time.Minute:
		return fmt.Sprintf("%dm%ds", d/time.Minute, d%time.Minute/time.Second)
	default:
		return fmt.Sprintf("%ds", d/time.Second)
	}
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func machineRow(m *api.Machine) []string {
	row := []string{m.GetName(), m.GetState(), m.GetDistro(), strconv.FormatUint(uint64(m.GetCpus()), 10),
		humanMiB(m.GetMemoryMib()), humanGiB(m.GetDiskGib()), m.GetIpAddress(), ""}
	if m.GetDefaultMachine() {
		row[7] = "yes"
	}
	return row
}

func printMachines(out io.Writer, machines []*api.Machine) error {
	rows := make([][]string, 0, len(machines))
	for _, m := range machines {
		rows = append(rows, machineRow(m))
	}
	return table(out, []string{"NAME", "STATE", "DISTRO", "CPUS", "MEMORY", "DISK", "IP", "DEFAULT"}, rows)
}

func printMachine(out io.Writer, m *api.Machine) error {
	return block(out,
		field{"name", m.GetName()},
		field{"id", m.GetId()},
		field{"state", m.GetState()},
		field{"distro", m.GetDistro()},
		field{"arch", m.GetArchitecture()},
		field{"cpus", strconv.FormatUint(uint64(m.GetCpus()), 10)},
		field{"memory", humanMiB(m.GetMemoryMib())},
		field{"disk", humanGiB(m.GetDiskGib())},
		field{"ip", m.GetIpAddress()},
		field{"pid", pidText(m.GetPid())},
		field{"default", yesNo(m.GetDefaultMachine())},
		field{"isolated", yesNo(m.GetIsolated())},
		field{"system", yesNo(m.GetSystem())},
	)
}

func pidText(pid uint32) string {
	if pid == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(pid), 10)
}

// dialUnixHTTP issues a GET against a Docker-style unix socket.
func unixGet(ctx context.Context, socket, path string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("docker API %s: %s", path, response.Status)
	}
	return json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(into)
}

func dockerSocket(root string) string { return filepath.Join(root, "run", "docker.sock") }

// systemVM finds the protected infrastructure VM, if the controller lists one.
func systemVM(ctx context.Context, conn *grpc.ClientConn) *api.Machine {
	response, err := api.NewMachineServiceClient(conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true})
	if err != nil {
		return nil
	}
	for _, m := range response.GetMachines() {
		if m.GetSystem() {
			return m
		}
	}
	return nil
}

func engineVMText(m *api.Machine) string {
	if m == nil {
		return ""
	}
	text := m.GetName() + " (" + m.GetState()
	if m.GetIpAddress() != "" {
		text += ", " + m.GetIpAddress()
	}
	return text + ")"
}

func renderSystemStatus(ctx context.Context, out io.Writer, conn *grpc.ClientConn, root string, status *api.StatusResponse) error {
	var total, running int
	if listed, err := api.NewMachineServiceClient(conn).ListMachines(ctx, &api.ListMachinesRequest{}); err == nil {
		total = len(listed.GetMachines())
		for _, m := range listed.GetMachines() {
			if m.GetState() == "running" {
				running++
			}
		}
	}
	boot := 3
	if config, err := api.NewSystemServiceClient(conn).GetConfig(ctx, &api.GetConfigRequest{Key: "boot_concurrency"}); err == nil && len(config.GetEntries()) == 1 {
		if value, err := strconv.Atoi(config.GetEntries()[0].GetValue()); err == nil && value >= 1 && value <= 16 {
			boot = value
		}
	}
	uptime := ""
	if status.GetStartedAt() != nil {
		uptime = humanDuration(time.Since(status.GetStartedAt().AsTime()))
	}
	workers := ""
	if !status.GetManagedVmCreation() {
		workers = "unavailable (VM creation disabled)"
	}
	return block(out,
		field{"version", status.GetVersion()},
		field{"state", status.GetState()},
		field{"uptime", uptime},
		field{"state root", root},
		field{"socket", status.GetSocketPath()},
		field{"vms", fmt.Sprintf("%d running / %d total", running, total)},
		field{"boot concurrency", strconv.Itoa(boot)},
		field{"native workers", workers},
	)
}

func renderDoctor(ctx context.Context, out io.Writer, conn *grpc.ClientConn, root string, d *api.DoctorResponse) error {
	rows := [][]string{
		{"virtualization", "ok", "Virtualization.framework"},
		{"controller", "ok", control.SocketPath(root)},
		{"cpus", "ok", fmt.Sprintf("%d-%d per VM", d.GetMinimumCpus(), d.GetMaximumCpus())},
		{"memory", "ok", fmt.Sprintf("%s-%s per VM", humanBytes(d.GetMinimumMemoryBytes()), humanBytes(d.GetMaximumMemoryBytes()))},
		{"state root", "ok", root},
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		rows[4] = []string{"state root", "missing", root}
	}
	socket := dockerSocket(root)
	if connection, err := net.DialTimeout("unix", socket, 300*time.Millisecond); err == nil {
		connection.Close()
		rows = append(rows, []string{"docker socket", "ok", socket})
	} else {
		rows = append(rows, []string{"docker socket", "down", socket})
	}
	if config, err := api.NewSystemServiceClient(conn).GetConfig(ctx, &api.GetConfigRequest{Key: "dns.enabled"}); err == nil && len(config.GetEntries()) == 1 {
		result, detail := "off", "enable with 'machctl dns enable'"
		if config.GetEntries()[0].GetValue() == "true" {
			result, detail = "on", control.DNSAddress()
		}
		rows = append(rows, []string{"dns", result, detail})
	}
	return table(out, []string{"CHECK", "RESULT", "DETAIL"}, rows)
}

// nextForEngine suggests the command that moves an engine toward running.
func nextForEngine(name string, engine *api.Engine) string {
	switch engine.GetState() {
	case "running", "reachable":
		return ""
	case "disabled":
		return "machctl docker enable"
	case "not configured":
		if name == "docker" {
			return "machctl docker import ABSOLUTE_STOPPED_MACHINE_DIRECTORY"
		}
		return ""
	}
	if strings.Contains(engine.GetDiagnostic(), "docker import") {
		return "machctl docker import ABSOLUTE_STOPPED_MACHINE_DIRECTORY"
	}
	if name == "docker" {
		return "machctl docker start"
	}
	return "machctl docker start (K3s shares the engine VM)"
}

func renderDockerStatus(ctx context.Context, out io.Writer, conn *grpc.ClientConn, root string, engine *api.Engine) error {
	var version, containers, images string
	if engine.GetState() == "running" {
		var info struct {
			ServerVersion     string
			Containers        int
			ContainersRunning int
			Images            int
		}
		if err := unixGet(ctx, dockerSocket(root), "/info", &info); err == nil {
			version = info.ServerVersion
			containers = fmt.Sprintf("%d running / %d total", info.ContainersRunning, info.Containers)
			images = strconv.Itoa(info.Images)
		}
	}
	detail := ""
	if engine.GetState() != "running" {
		detail = engine.GetDiagnostic()
	}
	return block(out,
		field{"state", engine.GetState()},
		field{"socket", dockerSocket(root)},
		field{"context", dockercontext.Name},
		field{"engine vm", engineVMText(systemVM(ctx, conn))},
		field{"version", version},
		field{"containers", containers},
		field{"images", images},
		field{"detail", detail},
		field{"next", nextForEngine("docker", engine)},
	)
}

func renderK3sStatus(ctx context.Context, out io.Writer, conn *grpc.ClientConn, root string, engine *api.Engine) error {
	port := uint16(26443)
	if state, err := legacy.Load(root); err == nil && state.Config.K3s.Port != 0 {
		port = state.Config.K3s.Port
	}
	detail := ""
	if engine.GetState() != "reachable" {
		detail = engine.GetDiagnostic()
	}
	return block(out,
		field{"state", engine.GetState()},
		field{"api", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))},
		field{"context", kubeContextName},
		field{"engine vm", engineVMText(systemVM(ctx, conn))},
		field{"detail", detail},
		field{"next", nextForEngine("k3s", engine)},
	)
}

func renderContainerStatus(out io.Writer, engine *api.Engine) error {
	if err := block(out,
		field{"state", engine.GetState()},
		field{"version", engine.GetVersion()},
		field{"detail", engine.GetDiagnostic()},
	); err != nil {
		return err
	}
	if len(engine.GetClusters()) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(engine.GetClusters()))
	for _, cluster := range engine.GetClusters() {
		rows = append(rows, []string{cluster.GetId(), cluster.GetState()})
	}
	return table(out, []string{"CLUSTER", "STATE"}, rows)
}

func renderNetworkStatus(ctx context.Context, out io.Writer, conn *grpc.ClientConn, root string) error {
	listed, err := api.NewMachineServiceClient(conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true})
	if err != nil {
		return err
	}
	var rows [][]string
	for _, m := range listed.GetMachines() {
		if m.GetState() != "running" {
			continue
		}
		mac, _ := worker.GuestNATMAC(m.GetId())
		rows = append(rows, []string{m.GetName(), "nat", m.GetIpAddress(), mac})
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "no running VMs (VMs use NAT networking)")
	} else if err := table(out, []string{"NAME", "NETWORK", "IP", "MAC"}, rows); err != nil {
		return err
	}
	dns := "disabled"
	if config, err := api.NewSystemServiceClient(conn).GetConfig(ctx, &api.GetConfigRequest{Key: "dns.enabled"}); err == nil &&
		len(config.GetEntries()) == 1 && config.GetEntries()[0].GetValue() == "true" {
		dns = "enabled"
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if err := block(out,
		field{"dns", control.DNSAddress() + " (" + dns + ")"},
		field{"proxy", control.ProxyAddress()},
	); err != nil {
		return err
	}
	var containers []struct {
		Names []string
		Ports []struct {
			IP          string
			PublicPort  uint16
			PrivatePort uint16
			Type        string
		}
	}
	if unixGet(ctx, dockerSocket(root), "/containers/json", &containers) != nil {
		return nil
	}
	var ports [][]string
	for _, container := range containers {
		for _, port := range container.Ports {
			if port.PublicPort == 0 {
				continue
			}
			name := ""
			if len(container.Names) != 0 {
				name = strings.TrimPrefix(container.Names[0], "/")
			}
			ports = append(ports, []string{fmt.Sprintf("127.0.0.1:%d", port.PublicPort),
				fmt.Sprintf("%d/%s", port.PrivatePort, port.Type), name})
		}
	}
	if len(ports) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	return table(out, []string{"PUBLISHED", "TARGET", "CONTAINER"}, ports)
}
