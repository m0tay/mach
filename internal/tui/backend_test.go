package tui

import (
	"context"
	"io"
	"os/exec"
)

type contractBackend struct{}

func (contractBackend) ListMachines(context.Context, MachineListRequest) ([]Machine, error) {
	return nil, nil
}
func (contractBackend) GetMachine(context.Context, string) (Machine, error) { return Machine{}, nil }
func (contractBackend) CreateMachine(context.Context, CreateMachineRequest) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) CloneMachine(context.Context, CloneMachineRequest) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) RenameMachine(context.Context, RenameMachineRequest) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) StartMachine(context.Context, string) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) StopMachine(context.Context, StopMachineRequest) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) RestartMachine(context.Context, string) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) DeleteMachine(context.Context, DeleteMachineRequest) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) SetDefaultMachine(context.Context, string) (Machine, error) {
	return Machine{}, nil
}
func (contractBackend) MachineLogs(context.Context, MachineLogRequest) (TextStream, error) {
	return contractTextStream{}, nil
}
func (contractBackend) ShellCommand(string) *exec.Cmd { return nil }
func (contractBackend) ListNetworks(context.Context) (NetworkList, error) {
	return NetworkList{}, nil
}
func (contractBackend) GetNetwork(context.Context, string) (Network, error) { return Network{}, nil }
func (contractBackend) ListEngines(context.Context) ([]Engine, error)       { return nil, nil }
func (contractBackend) GetEngine(context.Context, string) (Engine, error)   { return Engine{}, nil }
func (contractBackend) SetEngineState(context.Context, string, string) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) EngineLogs(context.Context, string, uint32) (string, error) { return "", nil }
func (contractBackend) DNSStatus(context.Context) (DNSStatus, error)               { return DNSStatus{}, nil }
func (contractBackend) SetDNSEnabled(context.Context, bool) (DNSStatus, error) {
	return DNSStatus{}, nil
}
func (contractBackend) SystemStatus(context.Context) (SystemStatus, error) {
	return SystemStatus{}, nil
}
func (contractBackend) Doctor(context.Context) (DoctorReport, error) { return DoctorReport{}, nil }
func (contractBackend) WatchEvents(context.Context, uint64) (EventStream, error) {
	return contractEventStream{}, nil
}
func (contractBackend) Upload(context.Context, TransferRequest) (Operation, error) {
	return Operation{}, nil
}
func (contractBackend) Download(context.Context, TransferRequest) (Operation, error) {
	return Operation{}, nil
}

type contractTextStream struct{}

func (contractTextStream) Recv() (string, error) { return "", io.EOF }
func (contractTextStream) Close() error          { return nil }

type contractEventStream struct{}

func (contractEventStream) Recv() (Event, error) { return Event{}, io.EOF }
func (contractEventStream) Close() error         { return nil }

var (
	_ MachineBackend   = contractBackend{}
	_ NetworkBackend   = contractBackend{}
	_ EngineBackend    = contractBackend{}
	_ SystemBackend    = contractBackend{}
	_ EventBackend     = contractBackend{}
	_ TransferBackend  = contractBackend{}
	_ DashboardBackend = contractBackend{}
)
