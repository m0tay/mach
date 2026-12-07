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

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type p3Controller struct {
	api.UnimplementedMachineServiceServer
	api.UnimplementedSystemServiceServer
	mode string
}

func (p3Controller) ListMachines(context.Context, *api.ListMachinesRequest) (*api.ListMachinesResponse, error) {
	return &api.ListMachinesResponse{Machines: []*api.Machine{
		{Name: "one", Id: "one", State: "running", System: true, IpAddress: "192.0.2.2"},
		{Name: "two", Id: "two", State: "stopped"},
	}}, nil
}

func (p3Controller) GetConfig(_ context.Context, request *api.GetConfigRequest) (*api.GetConfigResponse, error) {
	if request.GetKey() == "boot_concurrency" {
		return &api.GetConfigResponse{Entries: []*api.ConfigEntry{{Key: "boot_concurrency", Value: "4"}}}, nil
	}
	return &api.GetConfigResponse{Entries: []*api.ConfigEntry{{Key: "dns.enabled", Value: "true"}}}, nil
}

func (p p3Controller) Exec(stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse]) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	config := []byte("apiVersion: v1\n")
	if p.mode == "valid" {
		config = []byte("clusters:\n- cluster:\n    certificate-authority-data: Y2E=\nusers:\n- user:\n    client-certificate-data: Y2VydA==\n    client-key-data: a2V5\n")
	}
	if err := stream.Send(&api.ExecResponse{Payload: &api.ExecResponse_Stdout{Stdout: config}}); err != nil {
		return err
	}
	switch p.mode {
	case "error":
		return stream.Send(&api.ExecResponse{Payload: &api.ExecResponse_Error{Error: "guest failed"}})
	case "exit-error":
		return stream.Send(&api.ExecResponse{Payload: &api.ExecResponse_Stderr{Stderr: []byte("bad config")}})
		// The exit response is intentionally sent below for the normal path.
	case "eof":
		return nil
	}
	code := int32(0)
	if p.mode == "exit-error" {
		code = 2
	}
	return stream.Send(&api.ExecResponse{Payload: &api.ExecResponse_ExitCode{ExitCode: code}})
}

func p3Conn(t *testing.T, mode string) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	c := p3Controller{mode: mode}
	api.RegisterMachineServiceServer(server, c)
	api.RegisterSystemServiceServer(server, c)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	conn, err := grpc.DialContext(t.Context(), "buf", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }), grpc.WithInsecure())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestP3StatusBranches(t *testing.T) {
	bin := t.TempDir()
	docker := filepath.Join(bin, "docker")
	if err := os.WriteFile(docker, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	oldDocker := dockerCommandRunner
	dockerCommandRunner = func(context.Context, string, ...string) ([]byte, error) { return []byte(`{"Name":"mach"}`), nil }
	t.Cleanup(func() { dockerCommandRunner = oldDocker })
	if got := pidText(0); got != "" || pidText(7) != "7" {
		t.Fatal("pid formatting")
	}
	if got := machineRow(&api.Machine{Name: "n", State: "running"}); len(got) != 8 || got[3] != "0" {
		t.Fatalf("machine row: %#v", got)
	}
	root := t.TempDir()
	var out bytes.Buffer
	if err := printMachine(&out, root, &api.Machine{Id: "missing", Name: "n"}); err != nil || !strings.Contains(out.String(), "name") {
		t.Fatal(err, out.String())
	}
	conn := p3Conn(t, "")
	out.Reset()
	status := &api.StatusResponse{Version: "v", State: "ready", SocketPath: "/tmp/sock", StartedAt: timestamppb.Now(), ManagedVmCreation: false}
	if err := renderSystemStatus(t.Context(), &out, conn, root, status); err != nil || !strings.Contains(out.String(), "4") || !strings.Contains(out.String(), "unavailable") {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := renderDoctor(t.Context(), &out, conn, filepath.Join(root, "missing"), &api.DoctorResponse{}); !errors.Is(err, errChecksFailed) {
		t.Fatalf("doctor error = %v", err)
	}
	for _, state := range []string{"running", "stopped", "reachable"} {
		out.Reset()
		if err := renderDockerStatus(t.Context(), &out, conn, root, &api.Engine{State: state, Diagnostic: "diagnostic"}); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := renderK3sStatus(t.Context(), &out, conn, root, &api.Engine{State: state, Diagnostic: "diagnostic"}); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	if err := renderContainerStatus(&out, &api.Engine{State: "stopped", Version: "1", Diagnostic: "bad", Clusters: []*api.Cluster{{Id: "c", State: "failed"}}}); err != nil || !strings.Contains(out.String(), "CLUSTER") {
		t.Fatal(err, out.String())
	}
	if got := listening("127.0.0.1:1"); got != "down" {
		t.Fatal(got)
	}
}

func TestP3NetworkAndHumanOutput(t *testing.T) {
	conn := p3Conn(t, "")
	var out, errOut bytes.Buffer
	if err := renderNetworkStatus(t.Context(), &out, &errOut, conn, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "dns") || !strings.Contains(errOut.String(), "stopped") {
		t.Fatalf("network output=%q err=%q", out.String(), errOut.String())
	}
	root := t.TempDir()
	for _, tc := range []struct {
		command string
		msg     proto.Message
		want    string
	}{
		{"vm default", &api.GetMachineResponse{Machine: &api.Machine{Name: "dev"}}, "dev"},
		{"vm set-default", &api.SetDefaultMachineResponse{Machine: &api.Machine{Name: "dev"}}, "default:"},
		{"config list", &api.GetConfigResponse{Entries: []*api.ConfigEntry{{Key: "a", Value: "b"}}}, "a"},
		{"config set", &api.SetConfigResponse{Entry: &api.ConfigEntry{Key: "a", Value: "b"}}, "a: b"},
		{"system migrate", &api.MigrateResponse{SchemaVersion: 3}, "unchanged"},
		{"system migrate", &api.MigrateResponse{Changed: true, SchemaVersion: 3, BackupPath: "/tmp/b"}, "backup"},
		{"container status", &api.GetEngineResponse{Engine: &api.Engine{State: "running"}}, "state"},
	} {
		out.Reset()
		handled, err := renderHuman(t.Context(), &out, &errOut, conn, root, tc.command, false, tc.msg)
		if err != nil || !handled || (tc.want != "" && !strings.Contains(out.String(), tc.want)) {
			t.Fatalf("%s handled=%v err=%v out=%q", tc.command, handled, err, out.String())
		}
	}
	if handled, err := renderHuman(t.Context(), &out, &errOut, conn, root, "config get", false, &api.GetConfigResponse{}); err != nil || handled {
		t.Fatal(handled, err)
	}
	for _, err := range []error{errors.New("plain"), context.DeadlineExceeded} {
		_ = adminErrorMessage("vm ls", root, err)
	}
}

func TestP3ContainerAndKubeBranches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if code := runContainerSetup(t.Context(), []string{"--help"}, &out, &errOut); code != 0 {
		t.Fatal(code)
	}
	for _, args := range [][]string{{"bad"}, {"enable", "extra"}, {"--bad"}} {
		out.Reset()
		errOut.Reset()
		if code := runContainerDNS(t.Context(), args, &out, &errOut); code != exitUsage {
			t.Fatalf("dns args=%v code=%d", args, code)
		}
	}
	if code := runContainerSetup(t.Context(), []string{"--package", filepath.Join(t.TempDir(), "missing.pkg")}, &out, &errOut); code != exitFailure {
		t.Fatalf("setup code=%d err=%q", code, errOut.String())
	}
	if code := runContainerDNS(t.Context(), []string{"enable"}, &out, &errOut); code != exitFailure {
		t.Fatalf("dns code=%d", code)
	}
	runner := kubectlCommandRunner
	kubectlCommandRunner = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("output"), errors.New("failed")
	}
	t.Cleanup(func() { kubectlCommandRunner = runner })
	if _, err := (kubectlRunner{executable: "kubectl"}).Run(t.Context(), "get", "pods"); err == nil || !strings.Contains(err.Error(), "output") {
		t.Fatal(err)
	}
	for _, mode := range []string{"", "error", "exit-error", "eof"} {
		_, err := readK3sKubeconfig(t.Context(), p3Conn(t, mode))
		if mode == "" && err != nil {
			t.Fatal(err)
		}
		if mode != "" && err == nil {
			t.Fatalf("mode %s returned nil", mode)
		}
	}
	var kube bytes.Buffer
	if err := writeKubeconfig(t.Context(), p3Conn(t, "valid"), t.TempDir(), &kube); err != nil || !strings.Contains(kube.String(), "127.0.0.1:26443") {
		t.Fatal(err, kube.String())
	}
}

func TestP3RenderAndUnixErrors(t *testing.T) {
	var out bytes.Buffer
	if err := tableFor(&out, []string{"STATE"}, [][]string{{"unknown"}, {}}, styler{}); err != nil {
		t.Fatal(err)
	}
	if err := unixGet(t.Context(), filepath.Join(t.TempDir(), "missing.sock"), "/info", &struct{}{}); err == nil {
		t.Fatal("missing socket succeeded")
	}
	if got := engineVMText(nil); got != "" || engineVMText(&api.Machine{Name: "m", State: "running"}) != "m (running)" {
		t.Fatal("engine text")
	}
	if _, err := renderHuman(t.Context(), &out, &out, p3Conn(t, ""), t.TempDir(), "unknown", false, &api.StatusRequest{}); err != nil {
		t.Fatal(err)
	}
}

func TestP3FormattingAndStatusEdges(t *testing.T) {
	var out bytes.Buffer
	if err := printMachines(&out, []*api.Machine{{Name: "a", State: "running"}}); err != nil || !strings.Contains(out.String(), "NAME") {
		t.Fatal(err, out.String())
	}
	conn := p3Conn(t, "")
	out.Reset()
	if err := printMachinesHint(t.Context(), &out, &out, conn, []*api.Machine{{Name: "a"}}, false); err != nil || !strings.Contains(out.String(), "hidden") {
		t.Fatal(err, out.String())
	}
	for _, value := range []string{"running", "stopped", "starting", "failed", "other"} {
		_ = styleState(value, styler{on: true})
	}
	for _, value := range []string{"ok", "warn", "fail", "off", "other"} {
		_ = styleResult(value, styler{on: true})
	}
	if styleTableRow("x\n", []string{"STATE"}, []string{"running"}, styler{on: true}) == "" {
		t.Fatal("styled row disappeared")
	}
	if err := blockFor(&u4ErrorWriter{}, styler{}, field{"key", "value"}); err == nil {
		t.Fatal("write error swallowed")
	}
	for _, d := range []int64{-1, 0, 60, 3600, 86400} {
		if humanDuration(time.Duration(d)*time.Second) == "" {
			t.Fatal(d)
		}
	}
	for _, err := range []error{
		status.Error(codes.Unavailable, "dial unix failed"),
		status.Error(codes.NotFound, "machine x"),
		status.Error(codes.NotFound, "configuration key x"),
		status.Error(codes.NotFound, NoDefaultMachineHint),
		status.Error(codes.NotFound, "engine not configured"),
		status.Error(codes.DeadlineExceeded, "timeout"),
	} {
		if adminErrorMessage("docker status", t.TempDir(), err) == "" {
			t.Fatal(err)
		}
	}
}
