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

// Options configures Run.
type Options struct {
	// Resources are the views after the built-in VM view.
	Resources []Resource
	// Shell runs machctl command lines typed at ":".
	Shell Shell
}

// Shell makes ":" a machctl prompt. A line whose first word is in Groups runs
// "machctl <words...>" with the same arguments a shell would pass, in the
// background: the dashboard stays usable and the output streams into a pane.
// A lone word that is also a view name or alias (":vm", ":docker") switches
// view instead. Any other line is ":view [filter]".
type Shell struct {
	// Groups are the first words routed to machctl, such as "vm", "docker",
	// "help" and "version".
	Groups []string
	// Complete returns completions for the last element of args, which is the
	// word being typed ("" right after a space). args never includes "machctl".
	Complete func(ctx context.Context, args []string) []Completion
	// Usage returns the full usage line of the command that args names, such
	// as "machctl vm create DISTRO [--name NAME] ...", or "" if none matches.
	Usage func(args []string) string
	// Command returns the unstarted process for args. The dashboard sets its
	// stdout and stderr (stdin stays empty), starts it, and can interrupt it.
	Command func(args []string) *exec.Cmd
}

// Completion is one completion candidate: Value replaces the word being
// typed; Args (such as "DISTRO [--name NAME]" or a flag's "NAME") and Desc
// are shown beside it.
type Completion struct {
	Value string
	Args  string
	Desc  string
}
