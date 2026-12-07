package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/control"
	"github.com/m0tay/mach/internal/dockerapi"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func u3Conn(t *testing.T) (*grpc.ClientConn, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("MACH_HOME", root)
	if err := os.MkdirAll(filepath.Dir(control.SocketPath(root)), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", control.SocketPath(root))
	if err != nil {
		t.Skipf("sandbox does not permit Unix sockets: %v", err)
	}
	server := grpc.NewServer()
	controller := contractController{}
	api.RegisterMachineServiceServer(server, controller)
	api.RegisterSystemServiceServer(server, controller)
	api.RegisterEngineServiceServer(server, controller)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	conn, err := control.Connect(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn, root
}

func TestU3SmallHelpers(t *testing.T) {
	if got := shortID("sha256:0123456789abcdef"); got != "0123456789ab" {
		t.Fatalf("shortID = %q", got)
	}
	if got := shortID("abc"); got != "abc" {
		t.Fatalf("shortID short = %q", got)
	}
	if got := humanImageSize(-1); got != "0 B" {
		t.Fatalf("negative image size = %q", got)
	}
	ns, name := splitKubeID("ns/name")
	if ns != "ns" || name != "name" {
		t.Fatalf("split = %q/%q", ns, name)
	}
	ns, name = splitKubeID("name")
	if ns != "" || name != "name" {
		t.Fatalf("split bare = %q/%q", ns, name)
	}
	for _, tc := range []struct {
		n    int
		want string
	}{{1, "1 VM"}, {2, "2 VMs"}} {
		if got := plural(tc.n, "VM"); got != tc.want {
			t.Errorf("plural = %q", got)
		}
	}
	if got := nextForEngine(&api.Engine{State: "running"}); got != "" {
		t.Fatal(got)
	}
	if got := nextForEngine(&api.Engine{State: "disabled"}); got != "machctl docker enable" {
		t.Fatal(got)
	}
	if got := nextForEngine(&api.Engine{State: "not configured"}); got != "machctl docker import DIR" {
		t.Fatal(got)
	}
	if got := nextForEngine(&api.Engine{Diagnostic: "please docker import this"}); got != "machctl docker import DIR" {
		t.Fatal(got)
	}
	if got := nextForEngine(&api.Engine{State: "failed"}); got != "machctl docker start" {
		t.Fatal(got)
	}
	if got := listening("127.0.0.1:1"); got != "down" {
		t.Fatal(got)
	}
}

func TestU3ResourceMetadataAndErrors(t *testing.T) {
	resources := tuiResources(context.Background(), nil, t.TempDir())
	if len(resources) != 10 {
		t.Fatalf("resources = %d", len(resources))
	}
	for _, r := range resources {
		if r.Name() == "" || len(r.Columns()) == 0 {
			t.Errorf("bad resource %q", r.Name())
		}
	}
	missing := dockerapi.New(filepath.Join(t.TempDir(), "missing.sock"))
	for _, r := range []tui.Resource{&dockerContainers{client: missing}, &dockerImages{client: missing}} {
		if _, err := r.List(context.Background()); err == nil || !strings.Contains(err.Error(), "docker engine is stopped") {
			t.Errorf("%s error = %v", r.Name(), err)
		}
	}
	if _, err := (&kubePods{client: &lazyKube{}}).List(context.Background()); err == nil || !strings.Contains(err.Error(), "kubernetes is unavailable") {
		t.Errorf("kube error = %v", err)
	}
	if got, err := (&networkResource{}).Describe(context.Background(), tui.Row{}); err != nil || got == "" {
		t.Fatalf("network describe = %q, %v", got, err)
	}
	if got := (&dnsResource{}).Aliases(); got != nil {
		t.Fatal("dns aliases")
	}
}

func TestU3ActionCommandsAndMissingCLIs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, action := range []tui.Action{dockerShellAction("docker", "docker", func(r tui.Row) []string { return []string{"exec", r.ID} }), kubectlShellAction("pod")} {
		if action.Run == nil || action.Interactive != nil {
			t.Fatalf("action = %#v", action)
		}
		if _, err := action.Run(context.Background(), tui.Row{ID: "x"}); err == nil {
			t.Fatal("missing CLI returned no error")
		}
	}
	if len((&dockerContainers{}).Actions()) != 6 || len((&dockerImages{}).Actions()) != 1 || len((&kubeDeployments{}).Actions()) != 1 {
		t.Fatal("action shape changed")
	}
	if len((&kubeServices{}).Actions()) != 0 || len((&kubeNodes{}).Actions()) != 0 {
		t.Fatal("read-only actions changed")
	}
}

func TestU3StatusRenderers(t *testing.T) {
	tripwire := dockerCommandRunner
	dockerCommandRunner = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no mach context") }
	t.Cleanup(func() { dockerCommandRunner = tripwire })
	conn, root := u3Conn(t)
	status := &api.StatusResponse{Version: "1", State: "ready", SocketPath: "/tmp/m.sock", ManagedVmCreation: false, StartedAt: timestamppb.New(time.Now().Add(-time.Minute))}
	var out bytes.Buffer
	if err := renderSystemStatus(t.Context(), &out, conn, root, status); err != nil || !strings.Contains(out.String(), "native workers") {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := renderDoctor(t.Context(), &out, conn, filepath.Join(root, "missing"), &api.DoctorResponse{MinimumCpus: 1, MaximumCpus: 4, MinimumMemoryBytes: 1, MaximumMemoryBytes: 2}); !errors.Is(err, errChecksFailed) {
		t.Fatalf("doctor err = %v", err)
	}
	for _, engine := range []*api.Engine{{State: "running"}, {State: "disabled", Diagnostic: "disabled"}, {State: "reachable"}} {
		out.Reset()
		if err := renderDockerStatus(t.Context(), &out, conn, root, engine); err != nil || !strings.Contains(out.String(), "state") {
			t.Fatal(err, out.String())
		}
		out.Reset()
		if err := renderK3sStatus(t.Context(), &out, conn, root, engine); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	if err := renderContainerStatus(&out, &api.Engine{State: "stopped", Version: "v", Diagnostic: "bad", Clusters: []*api.Cluster{{Id: "c", State: "failed"}}}); err != nil || !strings.Contains(out.String(), "CLUSTER") {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := renderNetworkStatus(t.Context(), &out, &bytes.Buffer{}, conn, root); err != nil {
		t.Fatal(err)
	}
}

func TestU3KubeContextErrorsAndOutput(t *testing.T) {
	conn, root := u3Conn(t)
	if _, err := readK3sKubeconfig(context.Background(), nil); err == nil {
		t.Fatal("nil connection succeeded")
	}
	if err := writeKubeconfig(context.Background(), nil, root, &bytes.Buffer{}); err == nil {
		t.Fatal("write with nil connection succeeded")
	}
	var stderr bytes.Buffer
	old := kubectlCommandRunner
	kubectlCommandRunner = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("fake kubectl") }
	t.Cleanup(func() { kubectlCommandRunner = old })
	updateKubeContext(context.Background(), conn, root, &stderr)
	if !strings.Contains(stderr.String(), "kube context mach not updated") && !strings.Contains(stderr.String(), "kubectl not found") {
		t.Fatal(stderr.String())
	}
}

func TestU3JSONStatusRendering(t *testing.T) {
	conn, root := u3Conn(t)
	var out, errOut bytes.Buffer
	handled, err := renderHuman(t.Context(), &out, &errOut, conn, root, "system status", false, &api.StatusResponse{Version: "1", State: "ready"})
	if err != nil || !handled || !strings.Contains(out.String(), "version") {
		t.Fatal(handled, err, out.String())
	}
	if _, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
}
