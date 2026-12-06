package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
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

// These commands need stdin/a terminal, can stream indefinitely, or are
// lifecycle/import operations that do not belong in the dashboard prompt.
var tuiCommandExclusions = []string{
	"completion", "vm upload", "vm download", "vm export", "vm import", "vm run",
	"vm logs", "docker import", "system logs", "system uninstall", "container setup", "container dns",
}

var tuiExecutable = os.Executable

func tuiCommands(conn *grpc.ClientConn) []tui.Command {
	excluded := make(map[string]struct{}, len(tuiCommandExclusions))
	for _, command := range tuiCommandExclusions {
		excluded[command] = struct{}{}
	}
	commands := make([]tui.Command, 0, len(publicAdminCommands))
	for _, metadata := range publicAdminCommands {
		name := metadata.group
		if metadata.verb != "" {
			name += " " + metadata.verb
		}
		_, skipName := excluded[name]
		_, skipGroup := excluded[metadata.group]
		if skipName || skipGroup || metadata.usage == "" {
			continue
		}
		path := strings.Fields(name)
		command := tui.Command{Path: path, Usage: metadata.usage, Desc: metadata.desc}
		if kind := tuiArgumentKind(metadata.usage, path); kind != "" {
			command.Args = func(ctx context.Context, i int) []string {
				if i != 0 {
					return nil
				}
				return tuiMachineNames(ctx, conn)
			}
		} else if name == "config get" || name == "config set" {
			command.Args = func(ctx context.Context, i int) []string {
				if i != 0 {
					return nil
				}
				return tuiConfigKeys(ctx, conn)
			}
		} else if name == "vm create" {
			command.Args = func(_ context.Context, i int) []string {
				if i == 0 {
					return []string{"debian", "ubuntu"}
				}
				return nil
			}
		}
		commands = append(commands, command)
	}
	return commands
}

func tuiArgumentKind(usage string, path []string) string {
	fields := strings.Fields(usage)
	if len(fields) <= len(path) {
		return ""
	}
	for _, token := range fields[len(path):] {
		token = strings.Trim(token, "[]")
		switch token {
		case "MACHINE", "OLD", "SOURCE":
			return token
		}
	}
	return ""
}

func tuiMachineNames(ctx context.Context, conn *grpc.ClientConn) []string {
	request, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	response, err := api.NewMachineServiceClient(conn).ListMachines(request, &api.ListMachinesRequest{})
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(response.GetMachines()))
	for _, machine := range response.GetMachines() {
		names = append(names, machine.GetName())
	}
	return names
}

func tuiConfigKeys(ctx context.Context, conn *grpc.ClientConn) []string {
	request, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	response, err := api.NewSystemServiceClient(conn).GetConfig(request, &api.GetConfigRequest{})
	if err != nil {
		return nil
	}
	keys := make([]string, 0, len(response.GetEntries()))
	for _, entry := range response.GetEntries() {
		keys = append(keys, entry.GetKey())
	}
	return keys
}

func tuiCommandExec(ctx context.Context, args []string) (string, error) {
	request, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	self, err := tuiExecutable()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(request, self, args...)
	cmd.Args[0] = "machctl"
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		return "", err
	}
	defer stdin.Close()
	cmd.Stdin = stdin
	cmd.Env = append(os.Environ(), "NO_COLOR=1")
	output, err := cmd.CombinedOutput()
	if err == nil {
		return string(output), nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return string(output), fmt.Errorf("machctl exited with exit status %d", exitErr.ExitCode())
	}
	return string(output), err
}

func runTUI(ctx context.Context, stdout, stderr io.Writer) int {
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
	if err := tui.Run(ctx, controllerBackend{conn: conn}, controllerVersion(ctx, conn, version.Version), tui.Options{
		Resources: tuiResources(ctx, conn, root),
		Commands:  tuiCommands(conn),
		Exec:      tuiCommandExec,
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	return 0
}
