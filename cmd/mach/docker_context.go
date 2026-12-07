package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/m0tay/mach/internal/dockercontext"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type dockerCLIRunner struct{ executable string }

var dockerCommandRunner = func(ctx context.Context, executable string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, executable, args...).CombinedOutput()
}

func (r dockerCLIRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	output, err := dockerCommandRunner(ctx, r.executable, args...)
	if err == nil {
		return output, nil
	}
	message := strings.TrimSpace(string(output))
	if len(args) == 3 && args[0] == "context" && args[1] == "inspect" && args[2] == dockercontext.Name &&
		strings.Contains(message, `context "`+dockercontext.Name+`": context not found`) {
		return output, dockercontext.ErrNotFound
	}
	return output, fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, message)
}

func updateDockerContext(ctx context.Context, command, root string, conn *grpc.ClientConn, stderr io.Writer) error {
	if command == "docker stop" {
		return nil
	}
	executable, err := exec.LookPath("docker")
	if err != nil {
		if command == "docker disable" {
			return nil
		}
		return status.Error(codes.Unavailable, "Docker CLI is required for context handoff")
	}
	runner := dockerCLIRunner{executable: executable}
	if command == "docker disable" {
		err := dockercontext.Remove(ctx, runner)
		if errors.Is(err, dockercontext.ErrForeign) {
			return nil
		}
		if err != nil {
			return status.Error(codes.Unavailable, err.Error())
		}
		return nil
	}
	if err := dockercontext.Ensure(ctx, runner, filepath.Join(root, "run", "docker.sock")); err != nil {
		if errors.Is(err, dockercontext.ErrForeign) {
			return status.Error(codes.Aborted, err.Error())
		}
		return status.Error(codes.Unavailable, err.Error())
	}
	if conn != nil {
		updateKubeContext(ctx, conn, root, stderr)
	}
	return nil
}
