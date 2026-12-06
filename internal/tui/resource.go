package tui

import (
	"context"
	"os/exec"
)

// Resource is one k9s-style view, selected with ":name" or one of its aliases.
// The VM view is built in; cmd/mach supplies the others (Docker containers
// and images, Kubernetes workloads, and controller status views).
type Resource interface {
	// Name is the canonical view name, such as "vm" or "pods".
	Name() string
	// Aliases are extra names accepted by ":", such as "docker" or "k8s".
	Aliases() []string
	// Columns describes the table, in display order.
	Columns() []Column
	// List returns the current rows. An error is shown in place of the table
	// (for example "docker engine stopped: machctl docker start").
	List(ctx context.Context) ([]Row, error)
	// Actions are the keys available on a selected row.
	Actions() []Action
	// Describe returns the detail text for a row (JSON, YAML, or key: value
	// lines), shown in a scrollable pane.
	Describe(ctx context.Context, row Row) (string, error)
}

// Column is one table column. Priority 0 is never dropped; when the terminal
// is too narrow, the column with the highest priority is dropped first.
type Column struct {
	Title    string
	Width    int
	Priority int
}

// Row is one table row. ID identifies the object for actions (a container ID,
// "namespace/name" for Kubernetes objects). Cells align with Columns. State,
// when set, is the value used for state colouring.
type Row struct {
	ID    string
	Cells []string
	State string
}

// Action is a key bound to the selected row. Exactly one of Run or
// Interactive is set. Run output, when non-empty, opens in the text pane;
// Interactive hands the terminal to the returned command (shells, follow
// logs). Confirm asks "<Label> <row>? y to confirm" first. The view refreshes
// after every action.
type Action struct {
	Key         string
	Label       string
	Confirm     bool
	Run         func(ctx context.Context, row Row) (string, error)
	Interactive func(row Row) *exec.Cmd
}

// Command is a machctl verb that the ":" prompt can run, such as
// "docker start" or "vm stop [MACHINE]". ":docker" alone still switches to the
// docker view; ":docker start" runs the command when Path matches.
type Command struct {
	// Path is the command words, such as {"docker", "start"}.
	Path []string
	// Usage is the full form shown in the popup, such as "vm stop [MACHINE]".
	Usage string
	// Desc is the one-line description.
	Desc string
	// Args returns completion values for argument i (0-based, after Path), or
	// nil when that argument has no completion.
	Args func(ctx context.Context, i int) []string
}

// Options configures Run.
type Options struct {
	// Resources are the views after the built-in VM view.
	Resources []Resource
	// Commands are the machctl verbs the ":" prompt can run.
	Commands []Command
	// Exec runs a command line (Path followed by its arguments) and returns
	// its combined output, which opens in the text pane.
	Exec func(ctx context.Context, args []string) (string, error)
}
