// Package tui provides Mach's interactive VM dashboard.
package tui

import (
	"context"
	"os/exec"
)

// VM is the summary displayed by the dashboard.
type VM struct {
	Name, State, Distro, IP string
	CPUs                    uint32
	MemoryMiB, DiskGiB      uint64
	Default, System         bool
}

// Engine is the status of a host service such as Docker or Kubernetes.
type Engine struct{ Name, State, Detail string }

// Backend supplies dashboard data and operations. It is deliberately small so
// the controller can be connected without making the view depend on it.
type Backend interface {
	List(context.Context) ([]VM, []Engine, error)
	Start(context.Context, string) error
	Stop(context.Context, string) error
	Restart(context.Context, string) error
	Delete(context.Context, string) error
	Logs(context.Context, string) (string, error)
	ShellCommand(string) *exec.Cmd
}
