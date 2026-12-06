package tui

import (
	"context"
	"fmt"
	"os/exec"
)

type vmResource struct {
	b          Backend
	showSystem bool
	engines    []Engine
	system     map[string]bool
}

func newVMResource(b Backend) *vmResource { return &vmResource{b: b, system: make(map[string]bool)} }

func (r *vmResource) Name() string      { return "vm" }
func (r *vmResource) Aliases() []string { return []string{"vms"} }
func (r *vmResource) Columns() []Column {
	return []Column{{"NAME", 16, 0}, {"STATE", 9, 0}, {"DISTRO", 10, 0}, {"CPUS", 4, 1}, {"MEMORY", 12, 2}, {"IP", 15, 3}}
}
func (r *vmResource) List(ctx context.Context) ([]Row, error) {
	vms, engines, err := r.b.List(ctx)
	if err != nil {
		return nil, err
	}
	r.engines = engines
	rows := make([]Row, 0, len(vms))
	for _, vm := range vms {
		r.system[vm.Name] = vm.System
		if vm.System && !r.showSystem {
			continue
		}
		rows = append(rows, Row{ID: vm.Name, State: vm.State, Cells: []string{vm.Name, vm.State, vm.Distro, fmt.Sprint(vm.CPUs), fmt.Sprintf("%d MiB", vm.MemoryMiB), vm.IP}})
	}
	return rows, nil
}
func (r *vmResource) isSystem(name string) bool { return r.system[name] }
func (r *vmResource) Actions() []Action {
	return []Action{
		{Key: "s", Label: "start", Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Start(ctx, row.ID) }},
		{Key: "x", Label: "stop", Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Stop(ctx, row.ID) }},
		{Key: "r", Label: "restart", Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Restart(ctx, row.ID) }},
		{Key: "D", Label: "delete", Confirm: true, Run: func(ctx context.Context, row Row) (string, error) { return "", r.b.Delete(ctx, row.ID) }},
		{Key: "l", Label: "logs", Run: func(ctx context.Context, row Row) (string, error) { return r.b.Logs(ctx, row.ID) }},
		{Key: "enter", Label: "shell", Interactive: func(row Row) *exec.Cmd { return r.b.ShellCommand(row.ID) }},
		{Key: "o", Label: "shell", Interactive: func(row Row) *exec.Cmd { return r.b.ShellCommand(row.ID) }},
	}
}
func (r *vmResource) Describe(ctx context.Context, row Row) (string, error) {
	vms, _, err := r.b.List(ctx)
	if err != nil {
		return "", err
	}
	for _, vm := range vms {
		if vm.Name == row.ID {
			return fmt.Sprintf("name: %s\ndistro: %s\nstate: %s\nip: %s\ncpus: %d\nmemory: %d MiB\ndisk: %d GiB\ndefault: %t\nsystem: %t", vm.Name, vm.Distro, vm.State, vm.IP, vm.CPUs, vm.MemoryMiB, vm.DiskGiB, vm.Default, vm.System), nil
		}
	}
	return "", fmt.Errorf("VM %q not found", row.ID)
}
