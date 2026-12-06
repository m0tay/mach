package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/control"
	"github.com/m0tay/mach/internal/dockercontext"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/worker"
	"google.golang.org/grpc"
)

// errChecksFailed makes system doctor exit 1 after printing its table.
var errChecksFailed = errors.New("one or more checks failed")

const (
	diskWarnBytes = 10 << 30
	diskFailBytes = 1 << 30
)

func machineRow(m *api.Machine) []string {
	return []string{m.GetName(), m.GetState(), m.GetDistro(), strconv.FormatUint(uint64(m.GetCpus()), 10),
		humanMiB(m.GetMemoryMib()), humanGiB(m.GetDiskGib()), m.GetIpAddress(), yesNo(m.GetDefaultMachine())}
}

func plural(n int, singular string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %ss", n, singular)
}

func printMachines(out io.Writer, machines []*api.Machine) error {
	rows := make([][]string, 0, len(machines))
	for _, m := range machines {
		rows = append(rows, machineRow(m))
	}
	return table(out, []string{"NAME", "STATE", "DISTRO", "CPUS", "MEMORY", "DISK", "IP", "DEFAULT"}, rows)
}

// printMachinesHint lists machines and, when protected infrastructure is
// hidden, says so on stderr.
func printMachinesHint(ctx context.Context, out, errOut io.Writer, conn *grpc.ClientConn, machines []*api.Machine, system bool) error {
	if err := printMachines(out, machines); err != nil || system {
		return err
	}
	if all, err := api.NewMachineServiceClient(conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true}); err == nil {
		if hidden := len(all.GetMachines()) - len(machines); hidden > 0 {
			fmt.Fprintf(errOut, "%s hidden; use --system\n", plural(hidden, "system VM"))
		}
	}
	return nil
}

func printMachine(out io.Writer, root string, m *api.Machine) error {
	var path, share, created string
	if state, err := legacy.Load(root); err == nil {
		for _, descriptor := range state.Machines {
			if descriptor.ID != m.GetId() {
				continue
			}
			path = descriptor.Directory
			_, markerErr := os.Lstat(filepath.Join(descriptor.Directory, "mach-share-users"))
			share = yesNo(markerErr == nil)
			if !descriptor.CreatedAt.IsZero() {
				created = descriptor.CreatedAt.UTC().Format("2006-01-02 15:04 UTC")
			}
		}
	}
	ip := m.GetIpAddress()
	if ip == "" {
		ip = "-"
	}
	mac, _ := worker.GuestNATMAC(m.GetId())
	return block(out,
		field{"name", m.GetName()},
		field{"id", m.GetId()},
		field{"state", m.GetState()},
		field{"distro", m.GetDistro()},
		field{"arch", m.GetArchitecture()},
		field{"cpus", strconv.FormatUint(uint64(m.GetCpus()), 10)},
		field{"memory", humanMiB(m.GetMemoryMib())},
		field{"disk", humanGiB(m.GetDiskGib())},
		field{"ip", ip},
		field{"mac", mac},
		field{"pid", pidText(m.GetPid())},
		field{"path", path},
		field{"share users", share},
		field{"created", created},
		field{"default", yesNo(m.GetDefaultMachine())},
		field{"isolated", yesNo(m.GetIsolated())},
		field{"system", yesNo(m.GetSystem())},
		field{"logs", "machctl vm logs " + m.GetName()},
	)
}

func pidText(pid uint32) string {
	if pid == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(pid), 10)
}

func renderSystemStatus(ctx context.Context, out io.Writer, conn *grpc.ClientConn, root string, status *api.StatusResponse) error {
	var total, running, system int
	if listed, err := api.NewMachineServiceClient(conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true}); err == nil {
		total = len(listed.GetMachines())
		for _, m := range listed.GetMachines() {
			if m.GetState() == "running" {
				running++
			}
			if m.GetSystem() {
				system++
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
		field{"pid", pidText(peerPID(status.GetSocketPath()))},
		field{"uptime", uptime},
		field{"state root", root},
		field{"socket", status.GetSocketPath()},
		field{"log", "machctl system logs"},
		field{"vms", fmt.Sprintf("%d running / %d total (%d system)", running, total, system)},
		field{"boot concurrency", strconv.Itoa(boot)},
		field{"native workers", workers},
	)
}

type check struct{ name, result, detail, next string }

func renderDoctor(ctx context.Context, out io.Writer, conn *grpc.ClientConn, root string, d *api.DoctorResponse) error {
	hostMemory := ""
	if memory := hostMemoryBytes(); memory != 0 {
		hostMemory = "host " + humanBytes(memory) + ", "
	}
	checks := []check{
		{"virtualization", "ok", "Virtualization.framework available", ""},
		{"controller", "ok", control.SocketPath(root), ""},
		{"cpus", "ok", fmt.Sprintf("host %d, per VM %d-%d", runtime.NumCPU(), d.GetMinimumCpus(), d.GetMaximumCpus()), ""},
		{"memory", "ok", fmt.Sprintf("%sper VM %s-%s", hostMemory, humanBytes(d.GetMinimumMemoryBytes()), humanBytes(d.GetMaximumMemoryBytes())), ""},
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		checks = append(checks, check{"state root", "fail", root + " missing", "machctl system start"})
	} else {
		checks = append(checks, check{"state root", "ok", root, ""})
		if free, ok := freeBytes(root); ok {
			result, next := "ok", ""
			switch {
			case free < diskFailBytes:
				result, next = "fail", "free disk space on the state root volume"
			case free < diskWarnBytes:
				result, next = "warn", "free disk space on the state root volume"
			}
			checks = append(checks, check{"disk free", result, humanBytes(free) + " on " + root, next})
		}
	}
	socket := dockerSocket(root)
	if connection, err := net.DialTimeout("unix", socket, 300*time.Millisecond); err == nil {
		connection.Close()
		checks = append(checks, check{"docker socket", "ok", socket, ""})
	} else {
		checks = append(checks, check{"docker socket", "off", "not listening at " + socket, "machctl docker start"})
	}
	if config, err := api.NewSystemServiceClient(conn).GetConfig(ctx, &api.GetConfigRequest{Key: "dns.enabled"}); err == nil && len(config.GetEntries()) == 1 {
		if config.GetEntries()[0].GetValue() == "true" {
			checks = append(checks, check{"dns", "ok", control.DNSAddress(), ""})
		} else {
			checks = append(checks, check{"dns", "off", "disabled", "machctl dns enable"})
		}
	}
	rows := make([][]string, 0, len(checks))
	failed := false
	for _, c := range checks {
		rows = append(rows, []string{c.name, c.result, c.detail})
		failed = failed || c.result == "fail"
	}
	if err := table(out, []string{"CHECK", "RESULT", "DETAIL"}, rows); err != nil {
		return err
	}
	for _, c := range checks {
		if c.next != "" {
			if _, err := fmt.Fprintln(out, styleFor(out, false).Dim("next:")+" "+c.next); err != nil {
				return err
			}
		}
	}
	if failed {
		return errChecksFailed
	}
	return nil
}

// nextForEngine suggests the command that moves an unhealthy engine toward
// running. Healthy engines get none.
func nextForEngine(engine *api.Engine) string {
	switch engine.GetState() {
	case "running", "reachable":
		return ""
	case "disabled":
		return "machctl docker enable"
	case "not configured":
		return "machctl docker import DIR"
	}
	if strings.Contains(engine.GetDiagnostic(), "docker import") {
		return "machctl docker import DIR"
	}
	return "machctl docker start"
}

// dockerContextText reports whether the host Docker CLI knows the mach context.
func dockerContextText(ctx context.Context) string {
	state := "missing"
	if executable, err := exec.LookPath("docker"); err == nil {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if _, err := (dockerCLIRunner{executable: executable}).Run(ctx, "context", "inspect", dockercontext.Name); err == nil {
			state = "exists"
		}
	}
	return dockercontext.Name + " (" + state + ")"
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
		field{"docker context", dockerContextText(ctx)},
		field{"engine vm", engineVMText(systemVM(ctx, conn))},
		field{"version", version},
		field{"containers", containers},
		field{"images", images},
		field{"detail", detail},
		field{"next", nextForEngine(engine)},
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
		field{"kube context", kubeContextName},
		field{"engine vm", engineVMText(systemVM(ctx, conn))},
		field{"detail", detail},
		field{"next", nextForEngine(engine)},
	)
}

func renderContainerStatus(out io.Writer, engine *api.Engine) error {
	next := ""
	if engine.GetState() != "running" {
		next = "machctl container start"
	}
	if err := block(out,
		field{"state", engine.GetState()},
		field{"version", engine.GetVersion()},
		field{"detail", engine.GetDiagnostic()},
		field{"next", next},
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

func listening(address string) string {
	connection, err := net.DialTimeout("tcp", address, 300*time.Millisecond)
	if err != nil {
		return "down"
	}
	connection.Close()
	return "listening"
}

func renderNetworkStatus(ctx context.Context, out, errOut io.Writer, conn *grpc.ClientConn, root string) error {
	listed, err := api.NewMachineServiceClient(conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true})
	if err != nil {
		return err
	}
	var rows [][]string
	stopped := 0
	for _, m := range listed.GetMachines() {
		if m.GetState() != "running" {
			stopped++
			continue
		}
		mac, _ := worker.GuestNATMAC(m.GetId())
		rows = append(rows, []string{m.GetName(), "nat", m.GetIpAddress(), mac})
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "vms: none running (VMs use NAT networking)")
	} else if err := table(out, []string{"NAME", "NETWORK", "IP", "MAC"}, rows); err != nil {
		return err
	}
	if stopped > 0 {
		fmt.Fprintf(errOut, "%s not shown\n", plural(stopped, "stopped VM"))
	}
	dns := "disabled"
	if config, err := api.NewSystemServiceClient(conn).GetConfig(ctx, &api.GetConfigRequest{Key: "dns.enabled"}); err == nil &&
		len(config.GetEntries()) == 1 && config.GetEntries()[0].GetValue() == "true" {
		dns = "enabled"
	}
	proxy := control.ProxyAddress()
	var containers []struct {
		Names []string
		Ports []struct {
			PublicPort  uint16
			PrivatePort uint16
			Type        string
		}
	}
	_ = unixGet(ctx, dockerSocket(root), "/containers/json", &containers)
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
	portsText := ""
	if len(ports) == 0 {
		portsText = "none"
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if err := block(out,
		field{"dns", control.DNSAddress() + " (" + dns + ")"},
		field{"proxy", proxy + " (" + listening(proxy) + ")"},
		field{"ports", portsText},
	); err != nil {
		return err
	}
	if len(ports) == 0 {
		return nil
	}
	return table(out, []string{"PORTS", "TARGET", "CONTAINER"}, ports)
}
