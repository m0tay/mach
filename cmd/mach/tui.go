package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"golang.org/x/term"
	"google.golang.org/grpc"
)

type controllerBackend struct{ conn *grpc.ClientConn }

func (b controllerBackend) List(ctx context.Context) ([]tui.VM, []tui.Engine, error) {
	request, cancel := context.WithTimeout(ctx, controlRequestTimeout)
	response, err := api.NewMachineServiceClient(b.conn).ListMachines(request, &api.ListMachinesRequest{IncludeSystem: true})
	cancel()
	if err != nil {
		return nil, nil, err
	}
	vms := make([]tui.VM, 0, len(response.GetMachines()))
	for _, machine := range response.GetMachines() {
		vms = append(vms, tui.VM{Name: machine.GetName(), State: machine.GetState(), Distro: machine.GetDistro(), IP: machine.GetIpAddress(), CPUs: machine.GetCpus(), MemoryMiB: machine.GetMemoryMib(), DiskGiB: machine.GetDiskGib(), Default: machine.GetDefaultMachine(), System: machine.GetSystem()})
	}
	engines := make([]tui.Engine, 0, 2)
	for _, name := range []string{"docker", "k3s"} {
		request, cancel := context.WithTimeout(ctx, controlRequestTimeout)
		response, err := api.NewEngineServiceClient(b.conn).GetEngine(request, &api.GetEngineRequest{Name: name})
		cancel()
		if err != nil {
			return nil, nil, err
		}
		engine := response.GetEngine()
		engines = append(engines, tui.Engine{Name: name, State: engine.GetState(), Detail: engine.GetDiagnostic()})
	}
	return vms, engines, nil
}

func (b controllerBackend) Start(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, adminCommandTimeout("vm start"))
	defer cancel()
	_, err := api.NewMachineServiceClient(b.conn).StartMachine(ctx, &api.StartMachineRequest{Name: name})
	return err
}

func (b controllerBackend) Stop(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, adminCommandTimeout("vm stop"))
	defer cancel()
	_, err := api.NewMachineServiceClient(b.conn).StopMachine(ctx, &api.StopMachineRequest{Name: name})
	return err
}

func (b controllerBackend) Restart(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, adminCommandTimeout("vm restart"))
	defer cancel()
	_, err := restartMachine(ctx, api.NewMachineServiceClient(b.conn), name)
	return err
}

func (b controllerBackend) Delete(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, adminCommandTimeout("vm rm"))
	defer cancel()
	client := api.NewMachineServiceClient(b.conn)
	machine, err := client.GetMachine(ctx, &api.GetMachineRequest{Name: name})
	if err != nil {
		return err
	}
	if machine.GetMachine().GetSystem() {
		return fmt.Errorf("system VMs cannot be deleted")
	}
	_, err = client.DeleteMachine(ctx, &api.DeleteMachineRequest{Name: name})
	return err
}

func (b controllerBackend) Logs(ctx context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, controlRequestTimeout)
	defer cancel()
	client := api.NewMachineServiceClient(b.conn)
	text, err := streamMachineLogs(ctx, client, name, true)
	if err != nil {
		return "", err
	}
	if text != "" {
		return lastLines(text, 200), nil
	}
	text, err = streamMachineLogs(ctx, client, name, false)
	if err != nil {
		return "", err
	}
	if text == "" {
		return fmt.Sprintf("no log output yet for %s", name), nil
	}
	return lastLines(text, 200), nil
}

func streamMachineLogs(ctx context.Context, client api.MachineServiceClient, name string, console bool) (string, error) {
	stream, err := client.StreamMachineLogs(ctx, &api.StreamMachineLogsRequest{Name: name, Console: console})
	if err != nil {
		return "", err
	}
	var text []byte
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return string(text), nil
		}
		if err != nil {
			return "", err
		}
		text = append(text, chunk.GetData()...)
	}
}

func controllerVersion(ctx context.Context, conn *grpc.ClientConn, fallback string) string {
	request, cancel := context.WithTimeout(ctx, controlRequestTimeout)
	defer cancel()
	response, err := api.NewSystemServiceClient(conn).Status(request, &api.StatusRequest{})
	if err != nil || response.GetVersion() == "" {
		return fallback
	}
	return response.GetVersion()
}

func (b controllerBackend) ShellCommand(name string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	cmd := exec.Command(self, "-m", name)
	cmd.Args[0] = "mach"
	return cmd
}

func tuiStdoutIsTerminal(out io.Writer) bool {
	file, ok := out.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

func lastLines(text string, lines int) string {
	for start := len(text); start > 0 && lines >= 0; start-- {
		if text[start-1] == '\n' {
			lines--
			if lines < 0 {
				return text[start:]
			}
		}
	}
	return text
}

const controlRequestTimeout = 5 * time.Second
