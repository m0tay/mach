// Package tui provides Mach's interactive VM dashboard.
package tui

import (
	"context"
	"os/exec"
	"time"
)

// VM is the summary displayed by the legacy dashboard compatibility path.
// New dashboard code uses Machine; both types intentionally describe the
// controller without importing its generated API.
type VM struct {
	Name, State, Distro, IP string
	CPUs                    uint32
	MemoryMiB, DiskGiB      uint64
	Default, System         bool
}

// Machine is a controller-owned virtual machine.
type Machine struct {
	ID, Name, State, Distro, Architecture, IP string
	CPUs                                      uint32
	MemoryMiB, DiskGiB                        uint64
	Default, System, Isolated                 bool
	Network                                   NetworkAttachment
	// Problem says why the machine cannot be used; State is then "broken".
	Problem string
}

// DefaultMachineChecker is implemented by backends that can tell why the
// configured default VM does not resolve (deleted, or its metadata broken).
type DefaultMachineChecker interface {
	DefaultMachineProblem(context.Context) string
}

// NetworkAttachment is a machine's connection to a named network.
type NetworkAttachment struct {
	Name, Identity, MAC, Address, State string
}

// Engine is the status of a host service such as Docker or Kubernetes.
type Engine struct {
	Name, State, Detail, Version string
	Primary, Compatible          bool
	Clusters                     []Cluster
}

// Cluster is an engine-managed cluster.
type Cluster struct{ ID, State string }

// Operation identifies controller work that may outlive the initiating RPC.
type Operation struct{ ID, Resource, State, Error string }

// MachineListRequest controls the machine list shown by the dashboard.
type MachineListRequest struct{ IncludeSystem bool }

// CreateMachineRequest contains the fields accepted by the VM create form.
type CreateMachineRequest struct {
	Name, Distro, Image, Network string
	CPUs                         uint32
	MemoryMiB, DiskGiB           uint64
	Isolated, ShareUsers         bool
}

// CloneMachineRequest creates Name from Source.
type CloneMachineRequest struct{ Source, Name string }

// RenameMachineRequest renames Name to NewName.
type RenameMachineRequest struct{ Name, NewName string }

// StopMachineRequest describes a graceful or forced VM stop.
type StopMachineRequest struct {
	Name  string
	Force bool
}

// DeleteMachineRequest describes VM removal.
type DeleteMachineRequest struct {
	Name  string
	Force bool
}

// MachineLogRequest selects a controller-owned VM log source.
type MachineLogRequest struct {
	Machine string
	Source  MachineLogSource
	Follow  bool
}

// MachineLogSource identifies the log exposed by the controller.
type MachineLogSource string

const (
	// MachineLogWorker is the worker process log.
	MachineLogWorker MachineLogSource = "worker"
	// MachineLogConsole is the current serial console log.
	MachineLogConsole MachineLogSource = "console"
	// MachineLogPreviousConsole is the prior boot's serial console log.
	MachineLogPreviousConsole MachineLogSource = "previous-console"
)

// HelperStatus reports the named-network helper separately from definitions.
type HelperStatus struct {
	Available                            bool
	Socket, Version, Generation, Message string
}

// Network is a named network definition and its attached machines.
type Network struct {
	Name, Identity, Mode, CIDR, Gateway, DHCPStart, DHCPEnd, PoolStart, PoolEnd, BridgeInterface string
	MTU                                                                                          uint32
	Healthy                                                                                      bool
	Machines                                                                                     []Machine
}

// NetworkList is the named-network snapshot returned by the controller.
type NetworkList struct {
	Helper   HelperStatus
	Networks []Network
}

// DNSStatus separates configuration from observed reachability.
type DNSStatus struct {
	Enabled, Reachable bool
	Address, Resolver  string
}

// SystemStatus is the controller status shown in the top bar and system view.
type SystemStatus struct {
	Version, State, SocketPath string
	StartedAt                  time.Time
	ManagedVMCreation          bool
}

// DoctorReport is the result of a controller health check.
type DoctorReport struct {
	MinimumCPUs, MaximumCPUs               uint64
	MinimumMemoryBytes, MaximumMemoryBytes uint64
	Checks                                 []DoctorCheck
}

// DoctorCheck is one host readiness result. Detail is safe to display.
type DoctorCheck struct{ Name, State, Detail string }

// Event is a controller event. Sequence is immutable within the controller
// history and is used to resume an EventStream.
type Event struct {
	Sequence                uint64
	OccurredAt              time.Time
	Kind, Resource, Message string
}

// EventStream receives controller events until EOF, an error, or Close.
type EventStream interface {
	Recv() (Event, error)
	Close() error
}

// TextStream receives text chunks until EOF, an error, or Close.
type TextStream interface {
	Recv() (string, error)
	Close() error
}

// TransferRequest describes an upload or download. LocalPath is a host path;
// GuestPath is validated by the adapter before it crosses the guest boundary.
type TransferRequest struct {
	Machine, LocalPath, GuestPath string
	Overwrite                     bool
}

// MachineBackend owns VM lifecycle, logs, and the explicit shell handoff.
type MachineBackend interface {
	ListMachines(context.Context, MachineListRequest) ([]Machine, error)
	GetMachine(context.Context, string) (Machine, error)
	CreateMachine(context.Context, CreateMachineRequest) (Operation, error)
	CloneMachine(context.Context, CloneMachineRequest) (Operation, error)
	RenameMachine(context.Context, RenameMachineRequest) (Operation, error)
	StartMachine(context.Context, string) (Operation, error)
	StopMachine(context.Context, StopMachineRequest) (Operation, error)
	RestartMachine(context.Context, string) (Operation, error)
	DeleteMachine(context.Context, DeleteMachineRequest) (Operation, error)
	SetDefaultMachine(context.Context, string) (Machine, error)
	MachineLogs(context.Context, MachineLogRequest) (TextStream, error)
	ShellCommand(string) *exec.Cmd
}

// NetworkBackend owns named-network definitions and helper health.
type NetworkBackend interface {
	ListNetworks(context.Context) (NetworkList, error)
	GetNetwork(context.Context, string) (Network, error)
}

// EngineBackend owns Docker and K3s state and their controller-approved logs.
type EngineBackend interface {
	ListEngines(context.Context) ([]Engine, error)
	GetEngine(context.Context, string) (Engine, error)
	SetEngineState(ctx context.Context, name, desiredState string) (Operation, error)
	EngineLogs(ctx context.Context, name string, lines uint32) (string, error)
}

// SystemBackend owns controller status, DNS policy, and doctor checks.
type SystemBackend interface {
	DNSStatus(context.Context) (DNSStatus, error)
	SetDNSEnabled(context.Context, bool) (DNSStatus, error)
	SystemStatus(context.Context) (SystemStatus, error)
	Doctor(context.Context) (DoctorReport, error)
}

// EventBackend opens a cursor-resumable controller event stream.
type EventBackend interface {
	WatchEvents(ctx context.Context, afterSequence uint64) (EventStream, error)
}

// TransferBackend moves a file through the selected VM. Download must leave
// an existing local path untouched unless Overwrite is true.
type TransferBackend interface {
	Upload(context.Context, TransferRequest) (Operation, error)
	Download(context.Context, TransferRequest) (Operation, error)
}

// DashboardBackend is the controller-neutral contract used by the final
// dashboard. It deliberately contains domain structs and streams only; cmd/mach
// is responsible for translating gRPC, host files, and processes to it.
type DashboardBackend interface {
	MachineBackend
	NetworkBackend
	EngineBackend
	SystemBackend
	EventBackend
	TransferBackend
}

// Backend supplies dashboard data and operations for the old root model. Keep
// it until RunDashboard replaces the compatibility path.
type Backend interface {
	List(context.Context) ([]VM, []Engine, error)
	Start(context.Context, string) error
	Stop(context.Context, string) error
	Restart(context.Context, string) error
	Delete(context.Context, string) error
	Logs(context.Context, string) (string, error)
	ShellCommand(string) *exec.Cmd
}

// CreateDefaults are the controller's values for a new VM. Zero fields are
// unknown and leave the form field empty.
type CreateDefaults struct {
	Distro             string
	CPUs               uint32
	MemoryMiB, DiskGiB uint64
}

// CreateDefaultsProvider is implemented by backends that expose configured
// create defaults. The create form falls back to built-in values without it.
type CreateDefaultsProvider interface {
	CreateDefaults(context.Context) (CreateDefaults, error)
}

// CreateProgress is one phase update while a VM is created. Phase is a
// human label such as "Downloading image"; the byte fields are zero outside
// the download phase.
type CreateProgress struct {
	Phase                     string
	BytesDone, BytesPerSecond uint64
}

// ProgressCreator is implemented by backends whose create call reports
// progress. The callback may be called from any goroutine.
type ProgressCreator interface {
	CreateMachineWithProgress(context.Context, CreateMachineRequest, func(CreateProgress)) (Operation, error)
}
