package tui

import (
	"context"
	"os/exec"
	"time"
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
	// Muted rows belong to Mach rather than the user and render dimmed.
	Muted bool
}

// Values contains normalized values submitted by a dashboard form.
type Values map[string]string

// String returns a form value, or an empty string when it was not supplied.
func (v Values) String(name string) string { return v[name] }

// FieldKind controls the editor selected by the shared form overlay.
type FieldKind string

const (
	// FieldText accepts a single line of text.
	FieldText FieldKind = "text"
	// FieldBoolean accepts a true or false value.
	FieldBoolean FieldKind = "boolean"
	// FieldSelect accepts one of Options.
	FieldSelect FieldKind = "select"
)

// FieldOption is one stable select value and its human label. Description is
// an optional one-line explanation and Badge a short qualifier such as
// "experimental".
type FieldOption struct{ Value, Label, Description, Badge string }

// Field describes one input in a reusable action form. Validate receives all
// current values, so cross-field validation stays with the resource.
type Field struct {
	Name, Label, Placeholder, Default, Help string
	Kind                                    FieldKind
	Required                                bool
	Options                                 []FieldOption
	Validate                                func(Values) error
}

// Danger describes the confirmation required before an action can run.
type Danger uint8

const (
	// DangerNone needs no confirmation.
	DangerNone Danger = iota
	// DangerConfirm requires an explicit default-No confirmation.
	DangerConfirm
	// DangerTypedTarget requires typing the displayed object target.
	DangerTypedTarget
)

// Availability makes disabled actions discoverable instead of silently
// ignoring their keys.
type Availability struct {
	Enabled bool
	Reason  string
}

// ActionResult is returned by a rich action. At most one of Text, Stream, and
// Exec should be populated. Refresh asks the root to reload the resource when
// the action completes.
type ActionResult struct {
	Text    string
	Stream  TextStream
	Exec    *exec.Cmd
	Refresh bool
	// Quiet suppresses the "done" notice for actions whose effect is visible.
	Quiet bool
}

// Action is a key bound to the selected row. Run and Interactive are retained
// for legacy adapters. New resources use Execute, which can receive form
// Values and return a text stream, interactive process, or refresh request.
type Action struct {
	ID, Key, Label string
	Confirm        bool
	Danger         Danger
	Fields         []Field
	Availability   func(Row) Availability
	Primary        bool
	// Title heads the action's form; it defaults to the capitalised label.
	Title string
	// OperationLabel, when set, names the running operation in the status line.
	OperationLabel func(Row, Values) string
	Run            func(ctx context.Context, row Row) (string, error)
	Interactive    func(row Row) *exec.Cmd
	Execute        func(ctx context.Context, row Row, values Values) (ActionResult, error)
}

// Available reports whether this action can run for row. A nil availability
// predicate means the action is enabled.
func (a Action) Available(row Row) Availability {
	if a.Availability == nil {
		return Availability{Enabled: true}
	}
	return a.Availability(row)
}

// GlobalActionResource optionally exposes actions that do not require a row,
// such as VM create and system doctor.
type GlobalActionResource interface{ GlobalActions() []Action }

// EmptyState explains an empty resource without conflating it with a failed
// load or a filter that has no matches.
type EmptyState struct {
	Title, Detail, NextAction, Art string
}

// EmptyResource optionally supplies the unfiltered empty state for a resource.
type EmptyResource interface{ EmptyState() EmptyState }

// NoticeResource reports a warning found while listing, such as a broken VM
// or a default VM that no longer exists. The dashboard shows it when it
// changes.
type NoticeResource interface{ Notice() string }

// RefreshPolicy identifies event-driven invalidation and optional polling for
// views whose data can change outside the controller event stream.
type RefreshPolicy struct {
	EventKinds   []string
	VisibleEvery time.Duration
}

// RefreshingResource optionally declares how a resource stays current.
type RefreshingResource interface{ RefreshPolicy() RefreshPolicy }

// PrimaryActionResource optionally identifies an action ID that Enter should
// invoke for a row. An empty ID lets the root focus the inspector instead.
type PrimaryActionResource interface{ PrimaryAction(Row) string }

// Options configures Run.
type Options struct {
	// Resources are the views after the built-in VM view.
	Resources []Resource
	// Shell runs machctl command lines typed at ":".
	Shell Shell
	// Theme is the cached terminal theme for the dashboard. A zero value is a
	// plain theme; callers normally pass NewTheme(DetectCapabilities()).
	Theme Theme
	// Clock supplies all dashboard time. A nil clock selects RealClock.
	Clock Clock
	// KeyMap supplies global bindings. A zero map selects DefaultKeyMap.
	KeyMap KeyMap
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
	// Interactive reports commands that need the terminal, such as
	// "onboarding": the dashboard suspends and hands the terminal over
	// instead of streaming piped output into a pane.
	Interactive func(args []string) bool
	// Risk reports whether a raw machctl command needs a default-No confirmation.
	Risk func(args []string) Danger
}

// Completion is one completion candidate: Value replaces the word being
// typed; Args (such as "DISTRO [--name NAME]" or a flag's "NAME") and Desc
// are shown beside it.
type Completion struct {
	Value string
	Args  string
	Desc  string
}
