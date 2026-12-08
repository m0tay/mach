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

	"github.com/m0tay/mach/internal/dockerapi"
	"github.com/m0tay/mach/internal/kubeapi"
	"github.com/m0tay/mach/internal/kubecontext"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
)

const tuiListTimeout = 5 * time.Second

func tuiResources(_ context.Context, conn *grpc.ClientConn, root string) []tui.Resource {
	return tuiWorkloadResources(root, conn)
}

// tuiWorkloadResources returns the Docker and Kubernetes views. Controller
// resources belong to tui.CoreResources, which avoids presenting stale
// controller-status approximations alongside the authoritative views.
func tuiWorkloadResources(root string, conn *grpc.ClientConn) []tui.Resource {
	docker := dockerapi.New(filepath.Join(root, "run", "docker.sock"))
	kube := &lazyKube{conn: conn, root: root}
	return []tui.Resource{
		&dockerContainers{client: docker}, &dockerImages{client: docker},
		&kubePods{client: kube}, &kubeDeployments{client: kube}, &kubeServices{client: kube}, &kubeNodes{client: kube},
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
	return []tui.Action{
		dockerLifecycleAction("container.start", "s", "start", func(ctx context.Context, id string) error { return r.client.Start(ctx, id) }, func(row tui.Row) tui.Availability {
			if dockerRunning(row) {
				return unavailableWorkload("container is already running")
			}
			return availableWorkload()
		}),
		dockerLifecycleAction("container.stop", "x", "stop", func(ctx context.Context, id string) error { return r.client.Stop(ctx, id) }, func(row tui.Row) tui.Availability {
			if !dockerRunning(row) {
				return unavailableWorkload("container is not running")
			}
			return availableWorkload()
		}),
		dockerLifecycleAction("container.restart", "r", "restart", func(ctx context.Context, id string) error { return r.client.Restart(ctx, id) }, func(row tui.Row) tui.Availability {
			if !dockerRunning(row) {
				return unavailableWorkload("container is not running")
			}
			return availableWorkload()
		}),
		{
			ID: "container.remove", Key: "D", Label: "remove", Confirm: true, Danger: tui.DangerTypedTarget,
			Execute: func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
				err := r.client.RemoveContainer(ctx, row.ID, true)
				return tui.ActionResult{Refresh: err == nil}, err
			},
			Run: func(ctx context.Context, row tui.Row) (string, error) {
				return "", r.client.RemoveContainer(ctx, row.ID, true)
			},
		},
		{
			ID: "container.logs", Key: "l", Label: "logs",
			Execute: func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
				text, err := r.client.Logs(ctx, row.ID, 200)
				return tui.ActionResult{Text: text}, err
			},
			Run: func(ctx context.Context, row tui.Row) (string, error) { return r.client.Logs(ctx, row.ID, 200) },
		},
		dockerShellAction("docker", "docker", func(row tui.Row) []string { return []string{"--context", "mach", "exec", "-it", row.ID, "sh"} }),
	}
}
func (r *dockerContainers) Describe(ctx context.Context, row tui.Row) (string, error) {
	return r.client.Inspect(ctx, "container", row.ID)
}
func (*dockerContainers) EmptyState() tui.EmptyState {
	return tui.EmptyState{Title: "No containers", Detail: "Docker is running but has no containers.", NextAction: "docker --context mach ps -a"}
}
func (*dockerContainers) RefreshPolicy() tui.RefreshPolicy { return workloadRefreshPolicy() }
func (*dockerContainers) PrimaryAction(row tui.Row) string {
	if dockerRunning(row) {
		return "container.shell"
	}
	return ""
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
	return []tui.Action{{
		ID: "image.remove", Key: "D", Label: "remove", Confirm: true, Danger: tui.DangerTypedTarget,
		Execute: func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
			err := r.client.RemoveImage(ctx, row.ID, true)
			return tui.ActionResult{Refresh: err == nil}, err
		},
		Run: func(ctx context.Context, row tui.Row) (string, error) {
			return "", r.client.RemoveImage(ctx, row.ID, true)
		},
	}}
}
func (r *dockerImages) Describe(ctx context.Context, row tui.Row) (string, error) {
	return r.client.Inspect(ctx, "image", row.ID)
}
func (*dockerImages) EmptyState() tui.EmptyState {
	return tui.EmptyState{Title: "No images", Detail: "Docker is running but has no images.", NextAction: "docker --context mach pull IMAGE"}
}
func (*dockerImages) RefreshPolicy() tui.RefreshPolicy { return workloadRefreshPolicy() }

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
	return []tui.Action{{ID: "pod.logs", Key: "l", Label: "logs", Execute: func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
		ns, name := splitKubeID(row.ID)
		c, err := r.client.get(ctx)
		if err != nil {
			return tui.ActionResult{}, kubeUnavailable()
		}
		text, err := c.PodLogs(ctx, ns, name, 200)
		return tui.ActionResult{Text: text}, err
	}, Run: func(ctx context.Context, row tui.Row) (string, error) {
		ns, name := splitKubeID(row.ID)
		c, err := r.client.get(ctx)
		if err != nil {
			return "", kubeUnavailable()
		}
		return c.PodLogs(ctx, ns, name, 200)
	}}, {ID: "pod.delete", Key: "D", Label: "delete", Confirm: true, Danger: tui.DangerTypedTarget, Execute: func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
		ns, name := splitKubeID(row.ID)
		c, err := r.client.get(ctx)
		if err != nil {
			return tui.ActionResult{}, kubeUnavailable()
		}
		err = c.DeletePod(ctx, ns, name)
		return tui.ActionResult{Refresh: err == nil}, err
	}, Run: func(ctx context.Context, row tui.Row) (string, error) {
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
func (*kubePods) EmptyState() tui.EmptyState {
	return tui.EmptyState{Title: "No pods", Detail: "Kubernetes is running but has no pods.", NextAction: "kubectl --context mach get pods -A"}
}
func (*kubePods) RefreshPolicy() tui.RefreshPolicy { return workloadRefreshPolicy() }
func (*kubePods) PrimaryAction(row tui.Row) string {
	if kubeRunning(row) {
		return "pod.shell"
	}
	return ""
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
	return []tui.Action{{ID: "deployment.restart", Key: "r", Label: "rollout restart", Confirm: true, Danger: tui.DangerConfirm, Execute: func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
		ns, name := splitKubeID(row.ID)
		c, err := r.client.get(ctx)
		if err != nil {
			return tui.ActionResult{}, kubeUnavailable()
		}
		err = c.RestartDeployment(ctx, ns, name)
		return tui.ActionResult{Refresh: err == nil}, err
	}, Run: func(ctx context.Context, row tui.Row) (string, error) {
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
func (*kubeDeployments) EmptyState() tui.EmptyState {
	return tui.EmptyState{Title: "No deployments", Detail: "Kubernetes is running but has no deployments.", NextAction: "kubectl --context mach get deployments -A"}
}
func (*kubeDeployments) RefreshPolicy() tui.RefreshPolicy { return workloadRefreshPolicy() }
func (*kubeServices) Name() string                        { return "services" }
func (*kubeServices) Aliases() []string                   { return []string{"svc"} }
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
func (*kubeServices) EmptyState() tui.EmptyState {
	return tui.EmptyState{Title: "No services", Detail: "Kubernetes is running but has no services.", NextAction: "kubectl --context mach get services -A"}
}
func (*kubeServices) RefreshPolicy() tui.RefreshPolicy { return workloadRefreshPolicy() }
func (*kubeNodes) Name() string                        { return "nodes" }
func (*kubeNodes) Aliases() []string                   { return []string{"no"} }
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
func (*kubeNodes) EmptyState() tui.EmptyState {
	return tui.EmptyState{Title: "No nodes", Detail: "Kubernetes is unavailable.", NextAction: "machctl docker start"}
}
func (*kubeNodes) RefreshPolicy() tui.RefreshPolicy { return workloadRefreshPolicy() }

func dockerShellAction(key, cli string, args func(tui.Row) []string) tui.Action {
	a := tui.Action{ID: "container.shell", Key: "enter", Label: "shell", Primary: true, Availability: func(row tui.Row) tui.Availability {
		if !dockerRunning(row) {
			return unavailableWorkload("container is not running")
		}
		return availableWorkload()
	}}
	if _, err := exec.LookPath(cli); err != nil {
		a.Run = func(context.Context, tui.Row) (string, error) {
			return "", fmt.Errorf("%s CLI not found; install %s to open a shell", cli, cli)
		}
		a.Execute = func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
			text, err := a.Run(ctx, row)
			return tui.ActionResult{Text: text}, err
		}
	} else {
		a.Interactive = func(row tui.Row) *exec.Cmd { path, _ := exec.LookPath(cli); return exec.Command(path, args(row)...) }
		a.Execute = func(_ context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
			return tui.ActionResult{Exec: a.Interactive(row), Refresh: true}, nil
		}
	}
	return a
}
func kubectlShellAction(kind string) tui.Action {
	a := tui.Action{ID: kind + ".shell", Key: "enter", Label: "shell", Primary: true, Availability: func(row tui.Row) tui.Availability {
		if !kubeRunning(row) {
			return unavailableWorkload("pod is not running")
		}
		return availableWorkload()
	}}
	if _, err := exec.LookPath("kubectl"); err != nil {
		a.Run = func(context.Context, tui.Row) (string, error) {
			return "", errors.New("kubectl CLI not found; install kubectl to open a shell")
		}
		a.Execute = func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
			text, err := a.Run(ctx, row)
			return tui.ActionResult{Text: text}, err
		}
	} else {
		a.Interactive = func(row tui.Row) *exec.Cmd {
			path, _ := exec.LookPath("kubectl")
			ns, name := splitKubeID(row.ID)
			return exec.Command(path, "--context", "mach", "exec", "-it", "-n", ns, name, "--", "sh")
		}
		a.Execute = func(_ context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
			return tui.ActionResult{Exec: a.Interactive(row), Refresh: true}, nil
		}
	}
	return a
}

func dockerLifecycleAction(id, key, label string, run func(context.Context, string) error, availability func(tui.Row) tui.Availability) tui.Action {
	return tui.Action{
		ID: id, Key: key, Label: label, Availability: availability,
		Execute: func(ctx context.Context, row tui.Row, _ tui.Values) (tui.ActionResult, error) {
			err := run(ctx, row.ID)
			return tui.ActionResult{Refresh: err == nil}, err
		},
		Run: func(ctx context.Context, row tui.Row) (string, error) { return "", run(ctx, row.ID) },
	}
}

func workloadRefreshPolicy() tui.RefreshPolicy {
	return tui.RefreshPolicy{VisibleEvery: 2 * time.Second}
}

func dockerRunning(row tui.Row) bool { return strings.EqualFold(row.State, "running") }
func kubeRunning(row tui.Row) bool   { return strings.EqualFold(row.State, "running") }

func availableWorkload() tui.Availability { return tui.Availability{Enabled: true} }
func unavailableWorkload(reason string) tui.Availability {
	return tui.Availability{Reason: reason}
}
