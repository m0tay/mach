package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/control"
	"github.com/m0tay/mach/internal/dockerapi"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/kubeapi"
	"github.com/m0tay/mach/internal/kubecontext"
	"github.com/m0tay/mach/internal/tui"
	"github.com/m0tay/mach/internal/worker"
	"google.golang.org/grpc"
)

const tuiListTimeout = 5 * time.Second

func tuiResources(ctx context.Context, conn *grpc.ClientConn, root string) []tui.Resource {
	docker := dockerapi.New(filepath.Join(root, "run", "docker.sock"))
	kube := &lazyKube{conn: conn, root: root}
	return []tui.Resource{
		&dockerContainers{client: docker}, &dockerImages{client: docker},
		&kubePods{client: kube}, &kubeDeployments{client: kube}, &kubeServices{client: kube}, &kubeNodes{client: kube},
		&networkResource{conn: conn, docker: docker}, &dnsResource{conn: conn}, &configResource{conn: conn}, &systemResource{conn: conn, root: root},
	}
}

func withTUIListTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, tuiListTimeout)
}

func shortID(id string) string {
	return strings.TrimPrefix(id, "sha256:")[:min(12, len(strings.TrimPrefix(id, "sha256:")))]
}
func age(t time.Time) string        { return kubeapi.Age(t, time.Now()) }
func humanImageSize(n int64) string { return humanBytes(uint64(max(0, n))) }

type p2DockerClient interface {
	Containers(context.Context, bool) ([]dockerapi.Container, error)
	Images(context.Context) ([]dockerapi.Image, error)
	Start(context.Context, string) error
	Stop(context.Context, string) error
	Restart(context.Context, string) error
	RemoveContainer(context.Context, string, bool) error
	RemoveImage(context.Context, string, bool) error
	Logs(context.Context, string, int) (string, error)
	Inspect(context.Context, string, string) (string, error)
}

type dockerContainers struct{ client p2DockerClient }

func (*dockerContainers) Name() string      { return "containers" }
func (*dockerContainers) Aliases() []string { return []string{"docker", "ctr", "ps"} }
func (*dockerContainers) Columns() []tui.Column {
	return []tui.Column{{Title: "NAME", Width: 18, Priority: 0}, {Title: "STATE", Width: 12, Priority: 0}, {Title: "IMAGE", Width: 24, Priority: 2}, {Title: "STATUS", Width: 22, Priority: 3}, {Title: "PORTS", Width: 24, Priority: 4}, {Title: "ID", Width: 12, Priority: 5}}
}
func (r *dockerContainers) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	items, err := r.client.Containers(ctx, true)
	if err != nil {
		return nil, errors.New("docker engine is stopped — run machctl docker start")
	}
	rows := make([]tui.Row, 0, len(items))
	for _, c := range items {
		rows = append(rows, tui.Row{ID: c.ID, Cells: []string{c.Name, c.State, c.Image, c.Status, c.Ports, shortID(c.ID)}, State: c.State})
	}
	return rows, nil
}
func (r *dockerContainers) Actions() []tui.Action {
	return []tui.Action{{Key: "s", Label: "start", Run: func(ctx context.Context, row tui.Row) (string, error) { return "", r.client.Start(ctx, row.ID) }}, {Key: "x", Label: "stop", Run: func(ctx context.Context, row tui.Row) (string, error) { return "", r.client.Stop(ctx, row.ID) }}, {Key: "r", Label: "restart", Run: func(ctx context.Context, row tui.Row) (string, error) { return "", r.client.Restart(ctx, row.ID) }}, {Key: "D", Label: "remove", Confirm: true, Run: func(ctx context.Context, row tui.Row) (string, error) {
		return "", r.client.RemoveContainer(ctx, row.ID, true)
	}}, {Key: "l", Label: "logs", Run: func(ctx context.Context, row tui.Row) (string, error) { return r.client.Logs(ctx, row.ID, 200) }}, dockerShellAction("docker", "docker", func(row tui.Row) []string { return []string{"--context", "mach", "exec", "-it", row.ID, "sh"} })}
}
func (r *dockerContainers) Describe(ctx context.Context, row tui.Row) (string, error) {
	return r.client.Inspect(ctx, "container", row.ID)
}

type dockerImages struct{ client p2DockerClient }

func (*dockerImages) Name() string      { return "images" }
func (*dockerImages) Aliases() []string { return []string{"img"} }
func (*dockerImages) Columns() []tui.Column {
	return []tui.Column{{Title: "REPOSITORY", Width: 20, Priority: 0}, {Title: "TAG", Width: 16, Priority: 0}, {Title: "ID", Width: 12, Priority: 1}, {Title: "SIZE", Width: 12, Priority: 2}, {Title: "CREATED", Width: 10, Priority: 3}}
}
func (r *dockerImages) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	items, err := r.client.Images(ctx)
	if err != nil {
		return nil, errors.New("docker engine is stopped — run machctl docker start")
	}
	rows := make([]tui.Row, 0, len(items))
	for _, i := range items {
		rows = append(rows, tui.Row{ID: i.ID, Cells: []string{i.Repository, i.Tag, shortID(i.ID), humanImageSize(i.Size), age(i.Created)}})
	}
	return rows, nil
}
func (r *dockerImages) Actions() []tui.Action {
	return []tui.Action{{Key: "D", Label: "remove", Confirm: true, Run: func(ctx context.Context, row tui.Row) (string, error) {
		return "", r.client.RemoveImage(ctx, row.ID, true)
	}}}
}
func (r *dockerImages) Describe(ctx context.Context, row tui.Row) (string, error) {
	return r.client.Inspect(ctx, "image", row.ID)
}

type lazyKube struct {
	conn   *grpc.ClientConn
	root   string
	client p2KubeClient
}

type p2KubeClient interface {
	Pods(context.Context) ([]kubeapi.Pod, error)
	Deployments(context.Context) ([]kubeapi.Deployment, error)
	Services(context.Context) ([]kubeapi.Service, error)
	Nodes(context.Context) ([]kubeapi.Node, error)
	PodLogs(context.Context, string, string, int) (string, error)
	DeletePod(context.Context, string, string) error
	RestartDeployment(context.Context, string, string) error
	Get(context.Context, string, string, string) (string, error)
}

func (k *lazyKube) get(ctx context.Context) (p2KubeClient, error) {
	if k.client != nil {
		return k.client, nil
	}
	config, err := readK3sKubeconfig(ctx, k.conn)
	if err != nil {
		return nil, err
	}
	spec, err := kubecontext.Build(config, k3sPort(k.root))
	if err != nil {
		return nil, err
	}
	client, err := kubeapi.New(spec)
	if err == nil {
		k.client = client
	}
	return client, err
}
func kubeUnavailable() error {
	return errors.New("kubernetes is unavailable — run machctl docker start (K3s runs in mach-system)")
}

type kubePods struct{ client *lazyKube }
type kubeDeployments struct{ client *lazyKube }
type kubeServices struct{ client *lazyKube }
type kubeNodes struct{ client *lazyKube }

func (*kubePods) Name() string      { return "pods" }
func (*kubePods) Aliases() []string { return []string{"k8s", "po"} }
func (*kubePods) Columns() []tui.Column {
	return []tui.Column{{Title: "NAMESPACE", Width: 14, Priority: 1}, {Title: "NAME", Width: 24, Priority: 0}, {Title: "READY", Width: 8, Priority: 0}, {Title: "STATUS", Width: 14, Priority: 0}, {Title: "RESTARTS", Width: 9, Priority: 2}, {Title: "AGE", Width: 8, Priority: 3}, {Title: "IP", Width: 15, Priority: 4}, {Title: "NODE", Width: 18, Priority: 5}}
}
func (r *kubePods) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	c, err := r.client.get(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	items, err := c.Pods(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	rows := make([]tui.Row, 0, len(items))
	for _, p := range items {
		rows = append(rows, tui.Row{ID: p.Namespace + "/" + p.Name, Cells: []string{p.Namespace, p.Name, p.Ready, p.Status, strconv.Itoa(p.Restarts), age(p.Created), p.IP, p.Node}, State: p.Status})
	}
	return rows, nil
}
func (r *kubePods) Actions() []tui.Action {
	return []tui.Action{{Key: "l", Label: "logs", Run: func(ctx context.Context, row tui.Row) (string, error) {
		ns, name := splitKubeID(row.ID)
		c, err := r.client.get(ctx)
		if err != nil {
			return "", kubeUnavailable()
		}
		return c.PodLogs(ctx, ns, name, 200)
	}}, {Key: "D", Label: "delete", Confirm: true, Run: func(ctx context.Context, row tui.Row) (string, error) {
		ns, name := splitKubeID(row.ID)
		c, err := r.client.get(ctx)
		if err != nil {
			return "", kubeUnavailable()
		}
		return "", c.DeletePod(ctx, ns, name)
	}}, kubectlShellAction("pod")}
}
func (r *kubePods) Describe(ctx context.Context, row tui.Row) (string, error) {
	ns, name := splitKubeID(row.ID)
	c, err := r.client.get(ctx)
	if err != nil {
		return "", kubeUnavailable()
	}
	return c.Get(ctx, "pod", ns, name)
}
func splitKubeID(id string) (string, string) {
	ns, name, ok := strings.Cut(id, "/")
	if !ok {
		return "", id
	}
	return ns, name
}
func (*kubeDeployments) Name() string      { return "deployments" }
func (*kubeDeployments) Aliases() []string { return []string{"deploy"} }
func (*kubeDeployments) Columns() []tui.Column {
	return []tui.Column{{Title: "NAMESPACE", Width: 14, Priority: 1}, {Title: "NAME", Width: 24, Priority: 0}, {Title: "READY", Width: 9, Priority: 0}, {Title: "UP-TO-DATE", Width: 11, Priority: 1}, {Title: "AVAILABLE", Width: 10, Priority: 2}, {Title: "AGE", Width: 8, Priority: 3}}
}
func (r *kubeDeployments) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	c, err := r.client.get(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	items, err := c.Deployments(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	rows := make([]tui.Row, 0, len(items))
	for _, d := range items {
		rows = append(rows, tui.Row{ID: d.Namespace + "/" + d.Name, Cells: []string{d.Namespace, d.Name, d.Ready, strconv.Itoa(d.UpToDate), strconv.Itoa(d.Available), age(d.Created)}})
	}
	return rows, nil
}
func (r *kubeDeployments) Actions() []tui.Action {
	return []tui.Action{{Key: "r", Label: "rollout restart", Confirm: true, Run: func(ctx context.Context, row tui.Row) (string, error) {
		ns, name := splitKubeID(row.ID)
		c, err := r.client.get(ctx)
		if err != nil {
			return "", kubeUnavailable()
		}
		return "", c.RestartDeployment(ctx, ns, name)
	}}}
}
func (r *kubeDeployments) Describe(ctx context.Context, row tui.Row) (string, error) {
	ns, name := splitKubeID(row.ID)
	c, err := r.client.get(ctx)
	if err != nil {
		return "", kubeUnavailable()
	}
	return c.Get(ctx, "deployment", ns, name)
}
func (*kubeServices) Name() string      { return "services" }
func (*kubeServices) Aliases() []string { return []string{"svc"} }
func (*kubeServices) Columns() []tui.Column {
	return []tui.Column{{Title: "NAMESPACE", Width: 14, Priority: 1}, {Title: "NAME", Width: 22, Priority: 0}, {Title: "TYPE", Width: 12, Priority: 0}, {Title: "CLUSTER-IP", Width: 15, Priority: 1}, {Title: "EXTERNAL-IP", Width: 15, Priority: 2}, {Title: "PORTS", Width: 20, Priority: 3}, {Title: "AGE", Width: 8, Priority: 4}}
}
func (r *kubeServices) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	c, err := r.client.get(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	items, err := c.Services(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	rows := make([]tui.Row, 0, len(items))
	for _, s := range items {
		rows = append(rows, tui.Row{ID: s.Namespace + "/" + s.Name, Cells: []string{s.Namespace, s.Name, s.Type, s.ClusterIP, s.ExternalIP, s.Ports, age(s.Created)}})
	}
	return rows, nil
}
func (r *kubeServices) Actions() []tui.Action { return nil }
func (r *kubeServices) Describe(ctx context.Context, row tui.Row) (string, error) {
	ns, name := splitKubeID(row.ID)
	c, err := r.client.get(ctx)
	if err != nil {
		return "", kubeUnavailable()
	}
	return c.Get(ctx, "service", ns, name)
}
func (*kubeNodes) Name() string      { return "nodes" }
func (*kubeNodes) Aliases() []string { return []string{"no"} }
func (*kubeNodes) Columns() []tui.Column {
	return []tui.Column{{Title: "NAME", Width: 22, Priority: 0}, {Title: "STATUS", Width: 16, Priority: 0}, {Title: "ROLES", Width: 16, Priority: 1}, {Title: "VERSION", Width: 16, Priority: 2}, {Title: "INTERNAL-IP", Width: 16, Priority: 3}, {Title: "AGE", Width: 8, Priority: 4}}
}
func (r *kubeNodes) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	c, err := r.client.get(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	items, err := c.Nodes(ctx)
	if err != nil {
		return nil, kubeUnavailable()
	}
	rows := make([]tui.Row, 0, len(items))
	for _, n := range items {
		rows = append(rows, tui.Row{ID: n.Name, Cells: []string{n.Name, n.Status, n.Roles, n.Version, n.InternalIP, age(n.Created)}, State: n.Status})
	}
	return rows, nil
}
func (r *kubeNodes) Actions() []tui.Action { return nil }
func (r *kubeNodes) Describe(ctx context.Context, row tui.Row) (string, error) {
	c, err := r.client.get(ctx)
	if err != nil {
		return "", kubeUnavailable()
	}
	return c.Get(ctx, "node", "", row.ID)
}

func dockerShellAction(key, cli string, args func(tui.Row) []string) tui.Action {
	a := tui.Action{Key: "enter", Label: "shell"}
	if _, err := exec.LookPath(cli); err != nil {
		a.Run = func(context.Context, tui.Row) (string, error) {
			return "", fmt.Errorf("%s CLI not found; install %s to open a shell", cli, cli)
		}
	} else {
		a.Interactive = func(row tui.Row) *exec.Cmd { path, _ := exec.LookPath(cli); return exec.Command(path, args(row)...) }
	}
	return a
}
func kubectlShellAction(kind string) tui.Action {
	a := tui.Action{Key: "enter", Label: "shell"}
	if _, err := exec.LookPath("kubectl"); err != nil {
		a.Run = func(context.Context, tui.Row) (string, error) {
			return "", errors.New("kubectl CLI not found; install kubectl to open a shell")
		}
	} else {
		a.Interactive = func(row tui.Row) *exec.Cmd {
			path, _ := exec.LookPath("kubectl")
			ns, name := splitKubeID(row.ID)
			return exec.Command(path, "--context", "mach", "exec", "-it", "-n", ns, name, "--", "sh")
		}
	}
	return a
}

type kvResource struct {
	name     string
	aliases  []string
	conn     *grpc.ClientConn
	columns  []tui.Column
	list     func(context.Context) ([]tui.Row, error)
	describe func(context.Context, tui.Row) (string, error)
}

func (r *kvResource) Name() string          { return r.name }
func (r *kvResource) Aliases() []string     { return r.aliases }
func (r *kvResource) Columns() []tui.Column { return r.columns }
func (r *kvResource) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	return r.list(ctx)
}
func (*kvResource) Actions() []tui.Action { return nil }
func (r *kvResource) Describe(ctx context.Context, row tui.Row) (string, error) {
	return r.describe(ctx, row)
}

type networkResource struct {
	conn   *grpc.ClientConn
	docker p2DockerClient
}

func (r *networkResource) Name() string    { return "network" }
func (*networkResource) Aliases() []string { return nil }
func (*networkResource) Columns() []tui.Column {
	return []tui.Column{{Title: "NAME", Width: 22, Priority: 0}, {Title: "KIND", Width: 12, Priority: 0}, {Title: "ADDRESS", Width: 24, Priority: 1}, {Title: "DETAIL", Width: 24, Priority: 2}}
}
func (*networkResource) Actions() []tui.Action { return nil }
func (r *networkResource) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	machines, err := api.NewMachineServiceClient(r.conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true})
	if err != nil {
		return nil, err
	}
	rows := []tui.Row{}
	for _, m := range machines.GetMachines() {
		if m.GetState() == "running" {
			mac, _ := worker.GuestNATMAC(m.GetId())
			rows = append(rows, tui.Row{ID: m.GetName(), Cells: []string{m.GetName(), "nat", m.GetIpAddress(), mac}})
		}
	}
	if cs, err := r.docker.Containers(ctx, false); err == nil {
		for _, c := range cs {
			if c.Ports != "" {
				rows = append(rows, tui.Row{ID: c.ID, Cells: []string{c.Name, "published", c.Ports, c.Image}})
			}
		}
	}
	return rows, nil
}
func (*networkResource) Describe(context.Context, tui.Row) (string, error) {
	return "NAT addresses and published ports", nil
}

type dnsResource struct{ conn *grpc.ClientConn }

func (r *dnsResource) Name() string    { return "dns" }
func (*dnsResource) Aliases() []string { return nil }
func (*dnsResource) Columns() []tui.Column {
	return []tui.Column{{Title: "KEY", Width: 20, Priority: 0}, {Title: "VALUE", Width: 60, Priority: 0}}
}
func (*dnsResource) Actions() []tui.Action { return nil }
func (r *dnsResource) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	enabled := "disabled"
	if c, e := api.NewSystemServiceClient(r.conn).GetConfig(ctx, &api.GetConfigRequest{Key: "dns.enabled"}); e == nil && len(c.GetEntries()) == 1 && c.GetEntries()[0].GetValue() == "true" {
		enabled = "enabled"
	}
	return []tui.Row{{ID: "listener", Cells: []string{"listener", control.DNSAddress()}}, {ID: "resolver", Cells: []string{"resolver", enabled}}}, nil
}
func (*dnsResource) Describe(context.Context, tui.Row) (string, error) {
	return "machctl dns status", nil
}

type configResource struct{ conn *grpc.ClientConn }

func (r *configResource) Name() string    { return "config" }
func (*configResource) Aliases() []string { return nil }
func (*configResource) Columns() []tui.Column {
	return []tui.Column{{Title: "KEY", Width: 28, Priority: 0}, {Title: "VALUE", Width: 60, Priority: 0}}
}
func (*configResource) Actions() []tui.Action { return nil }
func (r *configResource) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	c, err := api.NewSystemServiceClient(r.conn).GetConfig(ctx, &api.GetConfigRequest{})
	if err != nil {
		return nil, err
	}
	rows := make([]tui.Row, 0, len(c.GetEntries()))
	for _, e := range c.GetEntries() {
		rows = append(rows, tui.Row{ID: e.GetKey(), Cells: []string{e.GetKey(), e.GetValue()}})
	}
	return rows, nil
}
func (*configResource) Describe(context.Context, tui.Row) (string, error) {
	return "change with: machctl config set KEY VALUE", nil
}

type systemResource struct {
	conn *grpc.ClientConn
	root string
}

func (r *systemResource) Name() string    { return "system" }
func (*systemResource) Aliases() []string { return nil }
func (*systemResource) Columns() []tui.Column {
	return []tui.Column{{Title: "KEY", Width: 24, Priority: 0}, {Title: "VALUE", Width: 64, Priority: 0}}
}
func (*systemResource) Actions() []tui.Action { return nil }
func (r *systemResource) List(ctx context.Context) ([]tui.Row, error) {
	ctx, cancel := withTUIListTimeout(ctx)
	defer cancel()
	s, err := api.NewSystemServiceClient(r.conn).Status(ctx, &api.StatusRequest{})
	if err != nil {
		return nil, err
	}
	m, _ := api.NewMachineServiceClient(r.conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true})
	rows := []tui.Row{{ID: "version", Cells: []string{"version", s.GetVersion()}}, {ID: "state", Cells: []string{"state", s.GetState()}}, {ID: "uptime", Cells: []string{"uptime", humanDuration(time.Since(s.GetStartedAt().AsTime()))}}}
	running, total, system := 0, 0, 0
	for _, v := range m.GetMachines() {
		total++
		if v.GetState() == "running" {
			running++
		}
		if v.GetSystem() {
			system++
		}
	}
	rows = append(rows, tui.Row{ID: "vms", Cells: []string{"vms", fmt.Sprintf("%d running / %d total (%d system)", running, total, system)}})
	for _, name := range []string{"docker", "k3s"} {
		e, _ := api.NewEngineServiceClient(r.conn).GetEngine(ctx, &api.GetEngineRequest{Name: name})
		if e.GetEngine() != nil {
			rows = append(rows, tui.Row{ID: name, Cells: []string{"engine " + name, e.GetEngine().GetState()}})
		}
	}
	return rows, nil
}
func (*systemResource) Describe(context.Context, tui.Row) (string, error) {
	return "machctl system status", nil
}
