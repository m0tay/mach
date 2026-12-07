package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/kubecontext"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc"
)

const defaultK3sPort = 26443

type kubectlRunner struct{ executable string }

var kubectlCommandRunner = func(ctx context.Context, executable string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, executable, args...).CombinedOutput()
}

func (r kubectlRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	output, err := kubectlCommandRunner(ctx, r.executable, args...)
	if err != nil {
		return output, fmt.Errorf("kubectl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

func k3sPort(root string) uint16 {
	if state, err := legacy.Load(root); err == nil && state.Config.K3s.Port != 0 {
		return state.Config.K3s.Port
	}
	return defaultK3sPort
}

// updateKubeContext makes K3s available to the host kubectl CLI. It is
// deliberately best-effort so Docker lifecycle commands remain successful.
func updateKubeContext(ctx context.Context, conn *grpc.ClientConn, root string, stderr io.Writer) {
	executable, err := exec.LookPath("kubectl")
	if err != nil {
		fmt.Fprintln(stderr, "kubectl not found; skipped kube context mach")
		return
	}
	deadline := time.Now().Add(2 * time.Minute)
	var config []byte
	for {
		config, err = readK3sKubeconfig(ctx, conn)
		if err == nil || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	if err == nil {
		var spec kubecontext.Spec
		spec, err = kubecontext.Build(config, k3sPort(root))
		if err == nil {
			err = kubecontext.Ensure(ctx, kubectlRunner{executable: executable}, spec)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "kube context mach not updated: %v\n", err)
	}
}

func readK3sKubeconfig(ctx context.Context, conn *grpc.ClientConn) ([]byte, error) {
	if conn == nil {
		return nil, errors.New("controller connection is required")
	}
	stream, err := api.NewMachineServiceClient(conn).Exec(ctx)
	if err != nil {
		return nil, err
	}
	if err := stream.Send(&api.ExecRequest{Payload: &api.ExecRequest_Start{Start: &api.ExecStart{Machine: "mach-system", User: "root", Arguments: []string{"cat", "/etc/rancher/k3s/k3s.yaml"}}}}); err != nil {
		return nil, err
	}
	if err := stream.CloseSend(); err != nil {
		return nil, err
	}
	var stdout, stderr strings.Builder
	for {
		response, err := stream.Recv()
		if err == io.EOF {
			return nil, errors.New("guest exec ended without an exit status")
		}
		if err != nil {
			return nil, err
		}
		switch payload := response.GetPayload().(type) {
		case *api.ExecResponse_Stdout:
			stdout.Write(payload.Stdout)
		case *api.ExecResponse_Stderr:
			stderr.Write(payload.Stderr)
		case *api.ExecResponse_Error:
			return nil, errors.New(payload.Error)
		case *api.ExecResponse_ExitCode:
			if payload.ExitCode != 0 {
				return nil, fmt.Errorf("cat K3s kubeconfig exited %d: %s", payload.ExitCode, strings.TrimSpace(stderr.String()))
			}
			return []byte(stdout.String()), nil
		}
	}
}

func writeKubeconfig(ctx context.Context, conn *grpc.ClientConn, root string, out io.Writer) error {
	config, err := readK3sKubeconfig(ctx, conn)
	if err != nil {
		return err
	}
	spec, err := kubecontext.Build(config, k3sPort(root))
	if err != nil {
		return err
	}
	data, err := spec.YAML()
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}
