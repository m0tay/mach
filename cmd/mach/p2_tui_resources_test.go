package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/dockerapi"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/kubeapi"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

type p2DockerFake struct {
	err        error
	containers []dockerapi.Container
	images     []dockerapi.Image
	log        string
	inspect    string
	called     []string
}

func (f *p2DockerFake) Containers(context.Context, bool) ([]dockerapi.Container, error) {
	f.called = append(f.called, "containers")
	return f.containers, f.err
}
func (f *p2DockerFake) Images(context.Context) ([]dockerapi.Image, error) {
	f.called = append(f.called, "images")
	return f.images, f.err
}
func (f *p2DockerFake) Start(context.Context, string) error {
	f.called = append(f.called, "start")
	return f.err
}
func (f *p2DockerFake) Stop(context.Context, string) error {
	f.called = append(f.called, "stop")
	return f.err
}
func (f *p2DockerFake) Restart(context.Context, string) error {
	f.called = append(f.called, "restart")
	return f.err
}
func (f *p2DockerFake) RemoveContainer(context.Context, string, bool) error {
	f.called = append(f.called, "remove-container")
	return f.err
}
func (f *p2DockerFake) RemoveImage(context.Context, string, bool) error {
	f.called = append(f.called, "remove-image")
	return f.err
}
func (f *p2DockerFake) Logs(context.Context, string, int) (string, error) {
	f.called = append(f.called, "logs")
	return f.log, f.err
}
func (f *p2DockerFake) Inspect(context.Context, string, string) (string, error) {
	f.called = append(f.called, "inspect")
	return f.inspect, f.err
}

type p2KubeFake struct {
	err         error
	pods        []kubeapi.Pod
	deployments []kubeapi.Deployment
	services    []kubeapi.Service
	nodes       []kubeapi.Node
	called      []string
}

func (f *p2KubeFake) Pods(context.Context) ([]kubeapi.Pod, error) {
	f.called = append(f.called, "pods")
	return f.pods, f.err
}
func (f *p2KubeFake) Deployments(context.Context) ([]kubeapi.Deployment, error) {
	f.called = append(f.called, "deployments")
	return f.deployments, f.err
}
func (f *p2KubeFake) Services(context.Context) ([]kubeapi.Service, error) {
	f.called = append(f.called, "services")
	return f.services, f.err
}
func (f *p2KubeFake) Nodes(context.Context) ([]kubeapi.Node, error) {
	f.called = append(f.called, "nodes")
	return f.nodes, f.err
}
func (f *p2KubeFake) PodLogs(context.Context, string, string, int) (string, error) {
	f.called = append(f.called, "logs")
	return "pod logs", f.err
}
func (f *p2KubeFake) DeletePod(context.Context, string, string) error {
	f.called = append(f.called, "delete")
	return f.err
}
func (f *p2KubeFake) RestartDeployment(context.Context, string, string) error {
	f.called = append(f.called, "restart")
	return f.err
}
func (f *p2KubeFake) Get(context.Context, string, string, string) (string, error) {
	f.called = append(f.called, "get")
	return "description", f.err
}

func p2Kube(t *testing.T, fake *p2KubeFake) *lazyKube { t.Helper(); return &lazyKube{client: fake} }

func TestP2DockerResources(t *testing.T) {
	f := &p2DockerFake{containers: []dockerapi.Container{{ID: "sha256:12345678901234", Name: "web", State: "running", Image: "nginx", Status: "Up", Ports: "80/tcp"}}, images: []dockerapi.Image{{ID: "sha256:12345678901234", Repository: "nginx", Tag: "latest", Size: 12, Created: time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC)}}, log: "logs", inspect: "inspect"}
	ctx := context.Background()
	rows, err := (&dockerContainers{client: f}).List(ctx)
	if err != nil || len(rows) != 1 || rows[0].Cells[5] != "123456789012" {
		t.Fatalf("containers: %#v %v", rows, err)
	}
	rows, err = (&dockerImages{client: f}).List(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("images: %#v %v", rows, err)
	}
	if got, err := (&dockerContainers{client: f}).Describe(ctx, tui.Row{ID: "c"}); err != nil || got != "inspect" {
		t.Fatal(got, err)
	}
	if got, err := (&dockerImages{client: f}).Describe(ctx, tui.Row{ID: "i"}); err != nil || got != "inspect" {
		t.Fatal(got, err)
	}
	for _, a := range (&dockerContainers{client: f}).Actions() {
		if a.Run != nil {
			_, _ = a.Run(ctx, tui.Row{ID: "x"})
		}
	}
	for _, a := range (&dockerImages{client: f}).Actions() {
		_, _ = a.Run(ctx, tui.Row{ID: "x"})
	}
	if got, err := (&dockerContainers{client: &p2DockerFake{err: errors.New("down")}}).List(ctx); err == nil || got != nil {
		t.Fatalf("docker error: %#v %v", got, err)
	}
	if got, err := (&dockerImages{client: &p2DockerFake{err: errors.New("down")}}).List(ctx); err == nil || got != nil {
		t.Fatalf("image error: %#v %v", got, err)
	}
	if rows, err := (&dockerContainers{client: &p2DockerFake{}}).List(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("empty containers: %#v %v", rows, err)
	}
}

func TestP2KubeResources(t *testing.T) {
	now := time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC)
	f := &p2KubeFake{pods: []kubeapi.Pod{{Namespace: "ns", Name: "pod", Ready: "1/1", Status: "Running", Restarts: 2, Created: now, IP: "10.0.0.2", Node: "node"}}, deployments: []kubeapi.Deployment{{Namespace: "ns", Name: "dep", Ready: "1/1", UpToDate: 1, Available: 1, Created: now}}, services: []kubeapi.Service{{Namespace: "ns", Name: "svc", Type: "ClusterIP", ClusterIP: "10.0.0.1", ExternalIP: "none", Ports: "80", Created: now}}, nodes: []kubeapi.Node{{Name: "node", Status: "Ready", Roles: "worker", Version: "v1", InternalIP: "10.0.0.3", Created: now}}}
	k := p2Kube(t, f)
	ctx := context.Background()
	resources := []tui.Resource{&kubePods{client: k}, &kubeDeployments{client: k}, &kubeServices{client: k}, &kubeNodes{client: k}}
	for _, r := range resources {
		rows, err := r.List(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %#v %v", r.Name(), rows, err)
		}
		if _, err := r.Describe(ctx, tui.Row{ID: "ns/name"}); err != nil {
			t.Fatal(r.Name(), err)
		}
	}
	for _, a := range (&kubePods{client: k}).Actions()[:2] {
		_, _ = a.Run(ctx, tui.Row{ID: "ns/pod"})
	}
	_, _ = (&kubeDeployments{client: k}).Actions()[0].Run(ctx, tui.Row{ID: "ns/dep"})
	bad := p2Kube(t, &p2KubeFake{err: errors.New("bad")})
	for _, r := range []tui.Resource{&kubePods{client: bad}, &kubeDeployments{client: bad}, &kubeServices{client: bad}, &kubeNodes{client: bad}} {
		if _, err := r.List(ctx); err == nil {
			t.Fatal(r.Name(), "missing error")
		}
		if _, err := r.Describe(ctx, tui.Row{ID: "x"}); err == nil {
			t.Fatal(r.Name(), "missing describe error")
		}
	}
	if _, err := (&kubePods{client: &lazyKube{}}).Actions()[0].Run(ctx, tui.Row{ID: "x"}); err == nil {
		t.Fatal("missing kube action error")
	}
}

// p2RPC and p2Conn remain shared test fixtures for controller completion and
// status tests in this package. Workload resources themselves do not use them.
type p2RPC struct {
	api.UnimplementedMachineServiceServer
	api.UnimplementedSystemServiceServer
	api.UnimplementedEngineServiceServer
	machines []*api.Machine
	config   *api.GetConfigResponse
	status   *api.StatusResponse
	engines  map[string]*api.Engine
	err      error
}

func (s p2RPC) ListMachines(context.Context, *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	return &api.ListMachinesResponse{Machines: s.machines}, s.err
}
func (s p2RPC) GetConfig(context.Context, *api.GetConfigRequest) (*api.GetConfigResponse, error) {
	return s.config, s.err
}
func (s p2RPC) Status(context.Context, *api.StatusRequest) (*api.StatusResponse, error) {
	return s.status, s.err
}
func (s p2RPC) GetEngine(_ context.Context, r *api.GetEngineRequest) (*api.GetEngineResponse, error) {
	return &api.GetEngineResponse{Engine: s.engines[r.GetName()]}, s.err
}

func p2Conn(t *testing.T, server p2RPC) *grpc.ClientConn {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	api.RegisterMachineServiceServer(grpcServer, server)
	api.RegisterSystemServiceServer(grpcServer, server)
	api.RegisterEngineServiceServer(grpcServer, server)
	go grpcServer.Serve(lis)
	t.Cleanup(func() { grpcServer.Stop(); lis.Close() })
	conn, err := grpc.NewClient("passthrough:///bufconn", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}
