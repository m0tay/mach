package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"github.com/m0tay/mach/internal/version"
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

var tuiExecutable = os.Executable

// machctlPath is the path the dashboard was started through. The dashboard
// only runs as "machctl", so this is the machctl link that makes the child
// dispatch as machctl; fall back to the executable itself.
func machctlPath() string {
	if filepath.Base(os.Args[0]) == "machctl" {
		if path, err := exec.LookPath(os.Args[0]); err == nil {
			if abs, err := filepath.Abs(path); err == nil {
				return abs
			}
		}
	}
	self, _ := tuiExecutable()
	return self
}

func tuiShell(conn *grpc.ClientConn) tui.Shell {
	groups := make([]string, 0)
	seen := make(map[string]bool)
	for _, command := range publicAdminCommands {
		if !seen[command.group] {
			seen[command.group] = true
			groups = append(groups, command.group)
		}
	}
	groups = append(groups, "help")
	self := machctlPath()
	return tui.Shell{
		Groups: groups,
		Complete: func(ctx context.Context, args []string) []tui.Completion {
			return completeMachctl(ctx, controllerCompletionSource{conn: conn}, args)
		},
		Usage: machctlUsage,
		Command: func(args []string) *exec.Cmd {
			// Runs in the background with piped output; the dashboard streams
			// it into a pane. self is the machctl link, so it dispatches as
			// machctl; NO_COLOR keeps the pane free of escape codes.
			cmd := exec.Command(self, args...)
			cmd.Args[0] = "machctl"
			if !interactiveMachctl(args) {
				cmd.Env = append(os.Environ(), "NO_COLOR=1")
			}
			return cmd
		},
		Interactive: interactiveMachctl,
	}
}

// interactiveMachctl names dashboard ":" commands that need the terminal.
func interactiveMachctl(args []string) bool {
	return len(args) == 1 && args[0] == "onboarding"
}

func runTUI(ctx context.Context, stdout, stderr io.Writer) int {
	// In the dashboard Ctrl-C is a key, so SIGINT only arrives while a ":"
	// command owns the terminal; it must stop that command, not the dashboard.
	// main still catches SIGINT, so it doesn't kill the process; keep SIGTERM.
	ctx, stop := signal.NotifyContext(context.WithoutCancel(ctx), syscall.SIGTERM)
	defer stop()
	root, err := stateRoot()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	conn, err := control.Connect(root)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUnavailable
	}
	defer conn.Close()
	if err := tui.RunDashboard(ctx, dashboardBackend{conn: conn}, controllerVersion(ctx, conn, version.Version), tui.Options{
		Resources: tuiResources(ctx, conn, root),
		Shell:     tuiShell(conn),
		Theme:     tui.NewTheme(tui.DetectCapabilities()),
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	return 0
}
