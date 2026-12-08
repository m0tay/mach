package main

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	if current, err := user.Current(); err == nil && os.Getenv("HOME") == current.HomeDir {
		panic("host side effect in test: real HOME")
	}
	// The root mach-networkd is a real host service; no unit test may reach it.
	if err := os.Setenv("MACH_NETWORK_SOCKET", filepath.Join(os.TempDir(), "mach-no-network-helper.sock")); err != nil {
		panic(err)
	}
	oldResolver := resolverRunner
	oldDocker := dockerCommandRunner
	oldKubectl := kubectlCommandRunner
	resolverRunner = func(context.Context, []string, []byte) error { panic("host side effect in test: resolver") }
	dockerCommandRunner = func(ctx context.Context, executable string, args ...string) ([]byte, error) {
		if filepath.IsAbs(executable) && filepath.HasPrefix(filepath.Clean(executable), filepath.Clean(os.TempDir())+string(filepath.Separator)) {
			return oldDocker(ctx, executable, args...)
		}
		panic("host side effect in test: docker")
	}
	kubectlCommandRunner = func(ctx context.Context, executable string, args ...string) ([]byte, error) {
		if filepath.IsAbs(executable) && filepath.HasPrefix(filepath.Clean(executable), filepath.Clean(os.TempDir())+string(filepath.Separator)) {
			return oldKubectl(ctx, executable, args...)
		}
		panic("host side effect in test: kubectl")
	}
	code := m.Run()
	resolverRunner, dockerCommandRunner, kubectlCommandRunner = oldResolver, oldDocker, oldKubectl
	os.Exit(code)
}

func TestGuardHomeIsNotReal(t *testing.T) {
	current, err := user.Current()
	if err == nil && filepath.Clean(current.HomeDir) == filepath.Clean(os.Getenv("HOME")) {
		t.Fatal("test HOME is the real user HOME")
	}
}
