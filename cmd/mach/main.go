package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/logx"
	"github.com/m0tay/mach/internal/machdns"
	"github.com/m0tay/mach/internal/menu"
	"github.com/m0tay/mach/internal/version"
	"github.com/m0tay/mach/internal/worker"
	"golang.org/x/term"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	exitFailure       = 1
	exitUsage         = 2
	exitNotFound      = 3
	exitConflict      = 4
	exitUnavailable   = 5
	maxDockerLogLines = 10000
)

var invocationRequestID string

// workerNetworkFile opens the inherited named-network descriptor. Only the
// controller's --network spawn passes it, so it is opened after the
// arguments validate, never for a malformed command line.
var workerNetworkFile = func() *os.File {
	return os.NewFile(uintptr(worker.NetworkAttachmentFD), "network")
}

func parseWorkerNetworkArgs(args []string) (*worker.FileHandleNetwork, error) {
	if len(args) == 0 {
		return nil, nil
	}
	if strings.HasPrefix(args[0], "--vmnet") {
		return nil, errors.New("--vmnet is retired; use --network MAC MTU")
	}
	if args[0] != "--network" {
		return nil, fmt.Errorf("unexpected worker network argument %q", args[0])
	}
	if len(args) != 3 {
		return nil, errors.New("--network requires MAC and MTU")
	}
	mtu, err := strconv.Atoi(args[2])
	if err != nil {
		return nil, fmt.Errorf("invalid --network MTU %q: %w", args[2], err)
	}
	return worker.NewFileHandleNetwork(workerNetworkFile(), args[1], mtu)
}

func init() {
	// VZVirtualMachine's default dispatch queue is the native main queue.
	if filepath.Base(os.Args[0]) == "machd" && len(os.Args) > 1 && (os.Args[1] == "menu-worker" || slices.Contains([]string{"worker-boot", "worker-agent-check", "worker-agent-serve", "worker-agent-bootstrap", "worker-agent-serve-managed", "worker-ephemeral-check", "worker-ephemeral-serve"}, os.Args[1])) {
		runtime.LockOSThread()
	}
}

func main() {
	name := filepath.Base(os.Args[0])
	ctx, stop := context.Background(), func() {}
	workerProcess := name == "machd" && len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "worker-")
	switch {
	case workerProcess:
		// A VM worker must never outlive termination: the first signal starts a
		// graceful guest stop, and a deadline or second signal exits it hard.
		ctx, stop = worker.WithTerminationSignals(ctx, worker.TerminationGrace)
	case name == "machd" || name == "machctl":
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	}
	if workerProcess {
		workerContext, stopWatchdog, err := worker.WithParentWatchdog(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailure)
		}
		ctx = workerContext
		previousStop := stop
		stop = func() { stopWatchdog(); previousStop() }
	}
	code := run(ctx, name, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, name string, args []string, stdout, stderr io.Writer) int {
	started := time.Now()
	requestID := ""
	machine := ""
	closeLog := func() error { return nil }
	if name == "mach" || name == "machctl" {
		if root, err := stateRoot(); err == nil {
			_, closeLog = logx.Setup(root, logx.ClientFile, name, version.Version)
		}
		ctx, requestID = logx.WithRequestID(ctx, os.Getenv("MACH_REQUEST_ID"))
		invocationArgs := args
		if name == "mach" {
			invocationArgs = []string{name}
			if start, err := parsePortal(args, currentWorkingDirectory(), os.LookupEnv); err == nil {
				machine = start.GetMachine()
			}
		}
		logx.From(ctx).Debug("invocation", "args", invocationArgs, "cwd", currentWorkingDirectory())
		defer func() {
			_ = closeLog()
		}()
		invocationRequestID = requestID
		defer func() { invocationRequestID = "" }()
	}
	return runWithLogging(ctx, name, args, stdout, stderr, started, requestID, machine)
}

func runWithLogging(ctx context.Context, name string, args []string, stdout, stderr io.Writer, started time.Time, requestID, machine string) int {
	setExit := func(code int) int {
		if name == "mach" || name == "machctl" {
			logx.From(ctx).Info("exit", "code", code, "duration_ms", logx.Ms(time.Since(started)), "machine", machine)
		}
		return code
	}
	if name != "machd" && len(args) == 1 && (args[0] == "--version" || name == "machctl" && args[0] == "version") {
		fmt.Fprintf(stdout, "%s %s\n", name, version.Version)
		return setExit(0)
	}
	switch name {
	case "machctl":
		return setExit(runAdmin(ctx, args, stdout, stderr))
	case "machd":
		if len(args) == 2 && args[0] == "worker-docker-relay" && args[1] != "" {
			root, err := stateRoot()
			if err == nil {
				err = control.ServeManagedDockerRelay(ctx, root, args[1], stderr)
			}
			if err != nil {
				fmt.Fprintln(stderr, err)
				return exitFailure
			}
			return 0
		}
		if slices.Equal(args, []string{"menu-worker"}) {
			root, err := stateRoot()
			if err == nil {
				var connection *grpc.ClientConn
				connection, err = control.Connect(root)
				if err == nil {
					defer connection.Close()
					err = menu.RunAppKit(ctx, menu.NewSource(connection))
				}
			}
			if err != nil {
				fmt.Fprintln(stderr, err)
				return exitUnavailable
			}
			return 0
		}
		if (len(args) == 7 || len(args) == 8 || len(args) == 9 && args[8] == "--no-rosetta") && args[0] == "worker-ephemeral-serve" {
			seedPath := ""
			if len(args) >= 8 {
				seedPath = args[7]
			}
			root, err := stateRoot()
			if err == nil {
				var listener net.Listener
				listener, err = control.ListenGuest(root, args[6])
				if err == nil {
					defer listener.Close()
					err = worker.ServeEphemeralGuest(ctx, listener, args[1], args[2], args[3], args[4], args[5], seedPath, len(args) == 8)
				}
			}
			if err != nil {
				fmt.Fprintln(stderr, err)
				if worker.IsAgentStartupTimeout(err) {
					return worker.AgentStartupTimeoutExitCode
				}
				return exitFailure
			}
			return 0
		}
		if len(args) == 5 && args[0] == "worker-ephemeral-check" {
			if err := worker.BootEphemeralSmoke(ctx, args[1], args[2], args[3], args[4]); err != nil {
				fmt.Fprintln(stderr, err)
				return exitFailure
			}
			fmt.Fprintln(stdout, "VM worker started and stopped with a disposable APFS clone")
			return 0
		}
		managed := len(args) > 0 && args[0] == "worker-agent-serve-managed"
		bootstrap := len(args) > 0 && args[0] == "worker-agent-bootstrap"
		var network *worker.FileHandleNetwork
		var natMAC string
		var shares []worker.HostShare
		var rosetta bool
		var err error
		if managed && len(args) >= 5 {
			extra := args[5:]
			rosetta = true
			if len(extra) > 0 && extra[0] == "--no-rosetta" {
				rosetta = false
				extra = extra[1:]
			}
			// --share-users is what a controller before per-path shares passes.
			if len(extra) > 0 && extra[0] == "--share-users" {
				shares = []worker.HostShare{{Path: worker.UsersSharePath}}
				extra = extra[1:]
			}
			for err == nil && len(extra) >= 2 && extra[0] == "--share" {
				var share worker.HostShare
				if share, err = worker.ParseShareArg(extra[1]); err == nil {
					shares = append(shares, share)
					extra = extra[2:]
				}
			}
			if len(extra) >= 2 && extra[0] == "--nat" {
				natMAC = extra[1]
				extra = extra[2:]
			} else if len(extra) > 0 {
				network, err = parseWorkerNetworkArgs(extra)
				extra = nil
			}
			if err == nil && len(extra) == 0 {
				args = args[:5]
			}
		}
		if bootstrap && len(args) == 7 && args[5] == "--legacy-nat" {
			natMAC = args[6]
			args = args[:5]
		}
		if err != nil {
			if network != nil {
				_ = network.Close()
			}
			fmt.Fprintln(stderr, err)
			return exitFailure
		}
		if network != nil {
			defer network.Close()
		}
		if len(args) == 5 && (managed || bootstrap || args[0] == "worker-agent-serve") {
			root, err := stateRoot()
			if err == nil {
				var listener net.Listener
				listener, err = control.ListenGuest(root, args[4])
				if err == nil {
					defer listener.Close()
					err = worker.ServeGuestAgent(ctx, listener, args[1], args[2], args[3], args[4], managed || bootstrap, shares, rosetta, network, natMAC, managed)
				}
			}
			if err != nil {
				fmt.Fprintln(stderr, err)
				if worker.IsAgentStartupTimeout(err) {
					return worker.AgentStartupTimeoutExitCode
				}
				return exitFailure
			}
			return 0
		}
		if len(args) == 5 && args[0] == "worker-agent-check" {
			if err := worker.CheckGuestAgent(ctx, args[1], args[2], args[3], args[4]); err != nil {
				fmt.Fprintln(stderr, err)
				return exitFailure
			}
			fmt.Fprintln(stdout, "Guest agent identity verified over Virtio")
			return 0
		}
		if len(args) == 4 && args[0] == "worker-boot" {
			if err := worker.BootSmoke(ctx, args[1], args[2], args[3]); err != nil {
				fmt.Fprintln(stderr, err)
				return exitFailure
			}
			fmt.Fprintln(stdout, "EFI VM worker started and stopped")
			return 0
		}
		if len(args) == 4 && args[0] == "worker-validate" {
			if err := worker.ValidateConfiguration(args[1], args[2], args[3]); err != nil {
				fmt.Fprintln(stderr, err)
				return exitFailure
			}
			fmt.Fprintln(stdout, "EFI VM configuration is valid")
			return 0
		}
		if slices.Equal(args, []string{"worker-probe"}) {
			if err := worker.WriteCapabilities(stdout); err != nil {
				fmt.Fprintln(stderr, err)
				return exitUnavailable
			}
			return 0
		}
		fixtures := slices.Equal(args, []string{"--fixture-workers"})
		if len(args) != 0 && !fixtures {
			fmt.Fprintln(stderr, "Usage: machd [--fixture-workers]")
			return exitUsage
		}
		if fixtures && os.Getenv("MACH_HOME") == "" {
			fmt.Fprintln(stderr, "--fixture-workers requires MACH_HOME to point to copied fixture metadata")
			return exitUsage
		}
		root, err := stateRoot()
		if err == nil && fixtures {
			resolved, resolveErr := filepath.EvalSymlinks(root)
			home, homeErr := os.UserHomeDir()
			if resolveErr != nil || homeErr != nil {
				fmt.Fprintln(stderr, "fixture state directory must exist")
				return exitUsage
			}
			defaultRoot := filepath.Join(home, ".mach")
			if resolvedDefault, err := filepath.EvalSymlinks(defaultRoot); err == nil {
				defaultRoot = resolvedDefault
			}
			if resolved == defaultRoot {
				fmt.Fprintln(stderr, "fixture workers require a separate state directory")
				return exitUsage
			}
			err = control.ServeFixtureWorkers(ctx, resolved)
		} else if err == nil {
			err = control.Serve(ctx, root)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitFailure
		}
		return 0
	default:
		if slices.Equal(args, []string{"--help"}) || slices.Equal(args, []string{"-h"}) {
			style := styleFor(stdout, false)
			fmt.Fprintln(stdout, style.Bold("Usage:")+" mach [-m MACHINE] [-u USER] [-C DIRECTORY] [-e KEY[=VALUE]] [--] [COMMAND...]")
			return setExit(0)
		}
		return setExit(runPortal(ctx, args, os.Stdin, stdout, stderr))
	}
}

func currentWorkingDirectory() string { cwd, _ := os.Getwd(); return cwd }

func runAdmin(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	style := styleFor(stdout, false)
	if len(args) == 0 {
		if !tuiStdoutIsTerminal(stdout) {
			fmt.Fprintln(stderr, adminUsageFor(style))
			return exitUsage
		}
		if code := firstRunGate(ctx, args, stdout, stderr); code >= 0 {
			return code
		}
		return runTUI(ctx, stdout, stderr)
	}
	if slices.Equal(args, []string{"--help"}) || slices.Equal(args, []string{"-h"}) {
		fmt.Fprintln(stdout, adminUsageFor(style))
		return 0
	}
	if len(args) > 0 && args[0] == "__complete" {
		completionArgs := args[1:]
		var source completionSource
		if completionNeedsSource(completionArgs) {
			root, err := stateRoot()
			if err == nil {
				conn, connectErr := control.Connect(root)
				if connectErr == nil {
					defer conn.Close()
					source = controllerCompletionSource{conn: conn}
				}
			}
		}
		for _, candidate := range completeMachctl(ctx, source, completionArgs) {
			fmt.Fprintf(stdout, "%s\t%s\n", candidate.Value, candidate.Desc)
		}
		return 0
	}
	if help, ok := adminCommandHelpFor(args, style); ok {
		fmt.Fprintln(stdout, help)
		return 0
	}

	if args[0] == "completion" {
		return runCompletion(args[1:], stdout, stderr)
	}
	if args[0] == "skill" {
		return runSkill(args, stdout, stderr)
	}
	if args[0] == "onboarding" {
		return runSetup(ctx, args[1:], stdout, stderr)
	}
	if code := firstRunGate(ctx, args, stdout, stderr); code >= 0 {
		return code
	}
	if len(args) >= 2 && args[0] == "docker" && args[1] == "relay" {
		if len(args) != 3 || args[2] == "" || os.Getenv("MACH_HOME") == "" {
			printError(stderr, "Usage: MACH_HOME=FIXTURE_DIRECTORY machctl docker relay MACHINE")
			return exitUsage
		}
		root, err := stateRoot()
		if err == nil {
			err = control.ServeDockerRelay(ctx, root, args[2], stderr)
		}
		if err != nil {
			return portalError(stderr, err)
		}
		return 0
	}

	if len(args) >= 2 && args[0] == "vm" && (args[1] == "upload" || args[1] == "download") {
		return runVMTransfer(ctx, args, os.Stdin, stdout, stderr)
	}

	if len(args) >= 2 && args[0] == "vm" && args[1] == "run" {
		if len(args) < 6 || args[2] != "--rm" || args[3] == "" || args[4] != "--" || args[5] == "" {
			printError(stderr, "Usage: machctl vm run --rm DISTRO -- COMMAND")
			return exitUsage
		}
		return streamPortal(ctx, &api.ExecStart{EphemeralDistro: args[3], Arguments: args[5:]}, os.Stdin, stdout, stderr)
	}
	if len(args) == 2 && args[0] == "system" && slices.Contains([]string{"start", "stop", "restart", "install", "uninstall"}, args[1]) {
		root, err := stateRoot()
		if err == nil {
			request, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			err = control.ChangeLaunchAgents(request, root, args[1])
			if err == nil && slices.Contains([]string{"install", "start", "restart"}, args[1]) {
				err = waitForController(request, root)
			}
		}
		if err != nil {
			printError(stderr, err.Error())
			switch {
			case errors.Is(err, control.ErrLaunchdUnavailable), status.Code(err) == codes.Unavailable,
				status.Code(err) == codes.DeadlineExceeded:
				return exitUnavailable
			case errors.Is(err, os.ErrNotExist):
				return exitNotFound
			default:
				return exitFailure
			}
		}
		return 0
	}
	if len(args) >= 2 && args[0] == "container" && args[1] == "dns" {
		return runContainerDNS(ctx, args[2:], stdout, stderr)
	}
	if len(args) >= 2 && args[0] == "container" && args[1] == "setup" {
		return runContainerSetup(ctx, args[2:], stdout, stderr)
	}

	if len(args) >= 2 && args[0] == "vm" && args[1] == "create" {
		for _, arg := range args[2:] {
			if strings.HasPrefix(arg, "--vmnet") {
				printError(stderr, "machctl vm create: --vmnet flags are retired; use --network NAME with a named network from programs.mach.networking")
				return exitUsage
			}
		}
		if containsAdminFlag(args[2:], "--isolated") && containsAdminFlag(args[2:], "--network") {
			printError(stderr, "machctl vm create: --isolated and --network are mutually exclusive")
			return exitUsage
		}
	}
	adminArgs, ok := parseAdminCommand(args)
	if !ok {
		printError(stderr, adminArgsProblem(args))
		return exitUsage
	}

	root, err := stateRoot()
	if err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	if adminArgs.command == "system logs" && adminArgs.file != "" {
		return runFileLogs(ctx, root, adminArgs, stdout, stderr)
	}
	if adminArgs.command == "system bundle" {
		return runSystemBundle(ctx, root, adminArgs.path, stdout, stderr)
	}
	conn, err := control.Connect(root)
	if err != nil {
		printError(stderr, err.Error())
		return exitUnavailable
	}
	defer conn.Close()

	timeout := adminCommandTimeout(adminArgs.command)
	request, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var response proto.Message
	if adminArgs.command == "k8s kubeconfig" {
		if err := writeKubeconfig(request, conn, root, stdout); err != nil {
			printError(stderr, adminErrorMessage(adminArgs.command, root, err))
			return exitCodeForError(err)
		}
		return 0
	}
	switch adminArgs.command {
	case "docker status", "k8s status", "builder status":
		engine := "docker"
		if adminArgs.command == "k8s status" {
			engine = "k3s"
		} else if adminArgs.command == "builder status" {
			engine = "linux-builder"
		}
		response, err = api.NewEngineServiceClient(conn).GetEngine(request, &api.GetEngineRequest{Name: engine})
	case "docker enable", "docker disable", "docker start", "docker stop", "docker restart":
		engine, desired, _ := engineStateRequest(adminArgs.command)
		response, err = api.NewEngineServiceClient(conn).SetEngineState(request,
			&api.SetEngineStateRequest{Name: engine, DesiredState: desired})
	case "builder enable", "builder disable", "builder gc":
		desired := map[string]string{"builder enable": "enabled", "builder disable": "disabled", "builder gc": "gc"}[adminArgs.command]
		response, err = api.NewEngineServiceClient(conn).SetEngineState(request,
			&api.SetEngineStateRequest{Name: "linux-builder", DesiredState: desired})
	case "docker import":
		response, err = api.NewEngineServiceClient(conn).ImportDocker(request,
			&api.ImportDockerRequest{SourceMachineDirectory: adminArgs.sourceDirectory})
	case "docker logs":
		response, err = api.NewEngineServiceClient(conn).DockerLogs(request,
			&api.DockerLogsRequest{Lines: adminArgs.lines})
	case "container status", "container doctor":
		response, err = api.NewEngineServiceClient(conn).GetEngine(request,
			&api.GetEngineRequest{Name: "container", IncludeClusters: adminArgs.command == "container doctor"})
	case "container start", "container stop":
		desired := "stopped"
		if adminArgs.command == "container start" {
			desired = "running"
		}
		response, err = api.NewEngineServiceClient(conn).SetEngineState(request,
			&api.SetEngineStateRequest{Name: "container", DesiredState: desired})
	case "system logs":
		logContext := request
		if adminArgs.follow {
			logContext = ctx
		}
		return runSystemLogs(logContext, api.NewSystemServiceClient(conn), adminArgs, stdout, stderr)
	case "config list", "config get":
		response, err = api.NewSystemServiceClient(conn).GetConfig(request, &api.GetConfigRequest{Key: adminArgs.configKey})
	case "config set":
		response, err = api.NewSystemServiceClient(conn).SetConfig(request,
			&api.SetConfigRequest{Key: adminArgs.configKey, Value: adminArgs.configValue})
	case "dns status":
		return runDNSStatus(request, api.NewSystemServiceClient(conn), adminArgs.json, stdout, stderr)
	case "dns enable", "dns disable":
		response, err = api.NewSystemServiceClient(conn).SetConfig(request,
			&api.SetConfigRequest{Key: "dns.enabled", Value: strconv.FormatBool(adminArgs.command == "dns enable")})
	case "system status":
		response, err = api.NewSystemServiceClient(conn).Status(request, &api.StatusRequest{})
	case "system doctor":
		response, err = api.NewSystemServiceClient(conn).Doctor(request, &api.DoctorRequest{})
	case "system migrate":
		response, err = api.NewSystemServiceClient(conn).Migrate(request, &api.MigrateRequest{Rollback: adminArgs.rollback})
	case "network ls":
		response, err = api.NewMachineServiceClient(conn).ListNetworks(request, &api.ListNetworksRequest{})
	case "network inspect":
		response, err = api.NewMachineServiceClient(conn).GetNetwork(request, &api.GetNetworkRequest{Name: adminArgs.name})
	case "vm ls", "network status":
		response, err = api.NewMachineServiceClient(conn).ListMachines(request,
			&api.ListMachinesRequest{IncludeSystem: adminArgs.system})
		if err == nil && adminArgs.command == "network status" && adminArgs.name != "" {
			response.(*api.ListMachinesResponse).Machines = machinesForNetwork(response.(*api.ListMachinesResponse).GetMachines(), adminArgs.name)
		}
	case "vm start":
		response, err = api.NewMachineServiceClient(conn).StartMachine(request, &api.StartMachineRequest{Name: adminArgs.name})
		if err == nil && !adminArgs.noWait {
			response, err = waitMachineReady(request, api.NewMachineServiceClient(conn), response.(*api.StartMachineResponse))
		}
	case "vm stop":
		response, err = api.NewMachineServiceClient(conn).StopMachine(request, &api.StopMachineRequest{Name: adminArgs.name, Force: adminArgs.force})
	case "vm logs":
		logContext := request
		if adminArgs.follow {
			logContext = ctx
		}
		return runMachineLogs(logContext, api.NewMachineServiceClient(conn), adminArgs, stdout, stderr)
	case "vm restart":
		var started *api.StartMachineResponse
		started, err = restartMachine(request, api.NewMachineServiceClient(conn), adminArgs.name)
		response = started
		if err == nil && !adminArgs.noWait {
			response, err = waitMachineReady(request, api.NewMachineServiceClient(conn), started)
		}
	case "vm inspect":
		response, err = api.NewMachineServiceClient(conn).GetMachine(request,
			&api.GetMachineRequest{Name: adminArgs.name, IncludeNetwork: true})
	case "vm create":
		image := adminArgs.image
		if image != "" && !strings.Contains(image, "://") {
			// The controller resolves paths from its own directory; send ours.
			if absolute, absErr := filepath.Abs(image); absErr == nil {
				image = absolute
			}
		}
		createRequest := &api.CreateMachineRequest{
			Name: adminArgs.name, Distro: adminArgs.distro, Image: image, Cpus: adminArgs.cpus,
			MemoryMib: adminArgs.memory, DiskGib: adminArgs.disk, Isolated: adminArgs.isolated, ShareUsers: adminArgs.shareUsers, Shares: adminArgs.shares,
			Network: adminArgs.network, ImageSha256: adminArgs.imageSHA256,
		}
		client := api.NewMachineServiceClient(conn)
		if adminArgs.json {
			response, err = client.CreateMachine(request, createRequest)
		} else {
			response, err = createMachineWithProgress(request, client, createRequest, stderr)
		}
	case "vm clone":
		response, err = api.NewMachineServiceClient(conn).CloneMachine(request,
			&api.CloneMachineRequest{Source: adminArgs.source, Name: adminArgs.name})
	case "vm rename":
		response, err = api.NewMachineServiceClient(conn).RenameMachine(request,
			&api.RenameMachineRequest{Name: adminArgs.source, NewName: adminArgs.name})
	case "vm export":
		response, err = api.NewMachineServiceClient(conn).ExportMachine(request,
			&api.ExportMachineRequest{Name: adminArgs.name, Destination: adminArgs.path})
	case "vm import":
		response, err = api.NewMachineServiceClient(conn).ImportMachine(request,
			&api.ImportMachineRequest{Source: adminArgs.path, Name: adminArgs.name, ShareUsers: adminArgs.shareUsers, Shares: adminArgs.shares})
	case "vm rm":
		response, err = api.NewMachineServiceClient(conn).DeleteMachine(request,
			&api.DeleteMachineRequest{Name: adminArgs.name, Force: adminArgs.force})
	case "vm default":
		if adminArgs.name == "" {
			response, err = api.NewMachineServiceClient(conn).GetMachine(request, &api.GetMachineRequest{})
		} else {
			response, err = api.NewMachineServiceClient(conn).SetDefaultMachine(request,
				&api.SetDefaultMachineRequest{Name: adminArgs.name})
		}
	}
	if err != nil && adminArgs.command == "network ls" && slices.Contains([]codes.Code{codes.Unimplemented, codes.Unavailable, codes.DeadlineExceeded}, status.Code(err)) {
		response = &api.ListNetworksResponse{Helper: &api.HelperStatus{Available: false, Socket: defaultNetworkHelperSocket(), Message: status.Convert(err).Message()}}
		err = nil
	}
	if err == nil && isDockerMutation(adminArgs.command) {
		handoff, cancelHandoff := context.WithTimeout(ctx, 2*time.Minute+30*time.Second)
		err = updateDockerContext(handoff, adminArgs.command, root, conn, stderr)
		cancelHandoff()
	}
	if err != nil {
		printError(stderr, adminErrorMessage(adminArgs.command, root, err))
		if adminArgs.command == "network inspect" && status.Code(err) == codes.NotFound {
			return exitFailure
		}
		return exitCodeForError(err)
	}
	if !adminArgs.json && !isDNSMutation(adminArgs.command) {
		renderCommand := adminArgs.command
		if adminArgs.command == "network status" && adminArgs.name != "" {
			renderCommand += " " + adminArgs.name
		}
		if handled, err := renderHuman(request, stdout, stderr, conn, root, renderCommand, adminArgs.system, response); handled {
			if errors.Is(err, errChecksFailed) {
				return exitFailure
			}
			if err != nil {
				printError(stderr, adminErrorMessage(adminArgs.command, root, err))
				return exitCodeForError(err)
			}
			return 0
		}
	}
	if adminArgs.command == "config get" && !adminArgs.json {
		for _, entry := range response.(*api.GetConfigResponse).GetEntries() {
			if _, err := fmt.Fprintln(stdout, entry.GetValue()); err != nil {
				return portalError(stderr, err)
			}
		}
		return 0
	}
	if isDNSMutation(adminArgs.command) {
		fmt.Fprintf(stdout, "dns: %sd\n", strings.TrimPrefix(adminArgs.command, "dns "))
		return syncResolver(ctx, adminArgs.command == "dns enable", stderr)
	}
	if adminArgs.json {
		var printErr error
		switch adminArgs.command {
		case "network status":
			printErr = printNetworkStatusJSON(request, stdout, conn, response.(*api.ListMachinesResponse))
		default:
			printErr = printResponse(stdout, response, true)
		}
		if printErr != nil {
			printError(stderr, printErr.Error())
			return exitFailure
		}
		return 0
	}
	if err := printResponse(stdout, response, false); err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	return 0
}

func adminCommandTimeout(command string) time.Duration {
	switch command {
	case "vm clone", "vm create":
		return 15 * time.Minute
	case "docker enable", "docker start":
		// The first enable or start on a fresh install creates mach-system and
		// installs Docker and K3s inside it.
		return 25 * time.Minute
	case "builder enable", "builder gc":
		// Provisioning installs guest packages; garbage collection can be lengthy.
		return 25 * time.Minute
	case "docker disable", "docker stop", "docker restart", "builder disable",
		"vm start", "vm restart": // starts may queue behind the controller's boot gate
		return 5 * time.Minute
	case "docker import", "vm export", "vm import":
		return 10 * time.Minute
	case "container start", "container stop":
		return 90 * time.Second
	case "vm stop":
		// The worker allows 30 s for guest poweroff plus 15 s for a forced stop;
		// the controller kills a worker still running after 50 s.
		return 75 * time.Second
	case "container status", "container doctor":
		return 20 * time.Second
	default:
		return control.RequestTimeout
	}
}

func waitForController(ctx context.Context, root string) error {
	conn, err := control.Connect(root)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = api.NewSystemServiceClient(conn).Status(ctx, &api.StatusRequest{}, grpc.WaitForReady(true))
	return err
}

// machineReadyPoll is how often vm start and restart check readiness.
var machineReadyPoll = 500 * time.Millisecond

// waitMachineReady blocks until the started VM's guest agent is ready, as
// mach does before running a command. The request deadline bounds it.
func waitMachineReady(ctx context.Context, client api.MachineServiceClient, started *api.StartMachineResponse) (*api.StartMachineResponse, error) {
	name := started.GetOperation().GetResource()
	for {
		resolved, err := client.GetMachine(ctx, &api.GetMachineRequest{Name: name})
		if err != nil {
			return nil, err
		}
		switch state := resolved.GetMachine().GetState(); state {
		case "running":
			started.Operation.State = state
			return started, nil
		case "starting":
		default:
			return nil, status.Errorf(codes.Unavailable, "%s stopped before it was ready (state %s); see machctl vm logs %s", name, state, name)
		}
		select {
		case <-ctx.Done():
			return nil, status.Errorf(codes.DeadlineExceeded, "%s is not ready yet; it keeps booting (check with machctl vm inspect %s)", name, name)
		case <-time.After(machineReadyPoll):
		}
	}
}

func restartMachine(ctx context.Context, client api.MachineServiceClient, name string) (*api.StartMachineResponse, error) {
	resolved, err := client.GetMachine(ctx, &api.GetMachineRequest{Name: name})
	if err != nil {
		return nil, err
	}
	machine := resolved.GetMachine()
	if machine.GetId() == "" {
		return nil, status.Error(codes.Internal, "controller returned a machine without an ID")
	}
	if machine.GetSystem() {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure cannot be restarted through the VM API")
	}
	_, err = client.StopMachine(ctx, &api.StopMachineRequest{Name: machine.GetId()})
	if err != nil && status.Code(err) != codes.NotFound {
		return nil, err
	}
	return client.StartMachine(ctx, &api.StartMachineRequest{Name: machine.GetId()})
}

type adminCommand struct {
	configKey       string
	configValue     string
	follow          bool
	command         string
	json            bool
	system          bool
	rollback        bool
	source          string
	sourceDirectory string
	name            string
	distro          string
	image           string
	imageSHA256     string
	cpus            uint32
	memory          uint64
	disk            uint64
	isolated        bool
	force           bool
	console         bool
	previous        bool
	path            string
	lines           uint32
	file            string
	level           string
	request         string
	since           time.Duration
	shareUsers      bool
	shares          []*api.HostShare
	noWait          bool
	network         string
}

// parseHostShare reads one --share value: an absolute host path, writable,
// or read-only with a trailing ":ro". A path that really ends in ":ro" is
// written with a trailing slash.
func parseHostShare(value string) (*api.HostShare, bool) {
	path, readOnly := strings.CutSuffix(value, ":ro")
	if !filepath.IsAbs(path) {
		return nil, false
	}
	return &api.HostShare{Path: filepath.Clean(path), ReadOnly: readOnly}, true
}

func containsAdminFlag(args []string, flag string) bool {
	for _, arg := range args {
		if arg == flag {
			return true
		}
	}
	return false
}

func parseAdminCommand(args []string) (adminCommand, bool) {
	if len(args) < 2 {
		return adminCommand{}, false
	}
	result := adminCommand{command: args[0] + " " + args[1]}
	if _, ok := controllerCommandSet[result.command]; !ok {
		return adminCommand{}, false
	}
	for index := 2; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg != "" && !strings.HasPrefix(arg, "-") && result.configKey == "" && (result.command == "config get" || result.command == "config set"):
			result.configKey = arg
		case arg != "" && !strings.HasPrefix(arg, "-") && result.configKey != "" && result.configValue == "" && result.command == "config set":
			result.configValue = arg
		case arg == "--follow" && result.command == "system logs" && !result.follow:
			result.follow = true
		case arg == "--file" && result.command == "system logs" && result.file == "" && index+1 < len(args):
			index++
			result.file = args[index]
			if result.file != "controller" && result.file != "client" && result.file != "stderr" {
				return adminCommand{}, false
			}
		case arg == "--level" && result.command == "system logs" && result.level == "" && index+1 < len(args):
			index++
			result.level = strings.ToLower(args[index])
			if !slogLevelValid(result.level) {
				return adminCommand{}, false
			}
		case arg == "--request" && result.command == "system logs" && result.request == "" && index+1 < len(args):
			index++
			result.request = args[index]
		case arg == "--since" && result.command == "system logs" && result.since == 0 && index+1 < len(args):
			index++
			var parseErr error
			result.since, parseErr = time.ParseDuration(args[index])
			if parseErr != nil || result.since < 0 {
				return adminCommand{}, false
			}
		case arg == "--follow" && result.command == "vm logs" && !result.follow && !result.previous:
			result.follow, result.console = true, true
		case arg == "--previous" && result.command == "vm logs" && !result.previous && !result.follow:
			result.previous, result.console = true, true
		case arg == "--console" && result.command == "vm logs":
			result.console = true
		case arg == "--rollback" && result.command == "system migrate" && !result.rollback:
			result.rollback = true
		case arg == "--json" && acceptsJSON(result.command) && !result.json:
			result.json = true
		case arg == "--lines" && result.command == "docker logs" && result.lines == 0 && index+1 < len(args):
			index++
			value, err := strconv.ParseUint(args[index], 10, 32)
			if err != nil || value == 0 || value > maxDockerLogLines {
				return adminCommand{}, false
			}
			result.lines = uint32(value)
		case arg == "--lines" && result.command == "system logs" && result.lines == 0 && index+1 < len(args):
			index++
			value, parseErr := strconv.ParseUint(args[index], 10, 32)
			if parseErr != nil || value == 0 {
				return adminCommand{}, false
			}
			result.lines = uint32(value)
		case arg == "--system" && !result.system && result.command == "vm ls":
			result.system = true
		case arg == "--name" && result.command == "vm create" && result.name == "" && index+1 < len(args):
			index++
			result.name = args[index]
		case arg == "--image" && result.command == "vm create" && result.image == "" && index+1 < len(args):
			index++
			result.image = args[index]
		case arg == "--image-sha256" && result.command == "vm create" && result.imageSHA256 == "" && index+1 < len(args):
			index++
			result.imageSHA256 = args[index]
		case arg == "--cpus" && result.command == "vm create" && result.cpus == 0 && index+1 < len(args):
			index++
			value, err := strconv.ParseUint(args[index], 10, 32)
			if err != nil || value == 0 {
				return adminCommand{}, false
			}
			result.cpus = uint32(value)
		case arg == "--memory" && result.command == "vm create" && result.memory == 0 && index+1 < len(args):
			index++
			value, err := strconv.ParseUint(args[index], 10, 64)
			if err != nil || value == 0 {
				return adminCommand{}, false
			}
			result.memory = value
		case arg == "--disk" && result.command == "vm create" && result.disk == 0 && index+1 < len(args):
			index++
			value, err := strconv.ParseUint(args[index], 10, 64)
			if err != nil || value == 0 {
				return adminCommand{}, false
			}
			result.disk = value
		case arg == "--no-wait" && (result.command == "vm start" || result.command == "vm restart") && !result.noWait:
			result.noWait = true
		case arg == "--isolated" && result.command == "vm create" && !result.isolated:
			result.isolated = true
		case arg == "--share" && (result.command == "vm create" || result.command == "vm import") && index+1 < len(args):
			index++
			share, ok := parseHostShare(args[index])
			if !ok {
				return adminCommand{}, false
			}
			result.shares = append(result.shares, share)
		case arg == "--share-users" && result.command == "vm create" && !result.shareUsers:
			result.shareUsers = true
		case arg == "--network" && result.command == "vm create" && result.network == "" && index+1 < len(args) && args[index+1] != "" && !strings.HasPrefix(args[index+1], "-"):
			index++
			result.network = args[index]
		case arg == "--force" && (result.command == "vm rm" || result.command == "vm stop") && !result.force:
			result.force = true
		case len(arg) > 0 && arg[0] != '-' && result.source == "" && (result.command == "vm clone" || result.command == "vm rename"):
			result.source = arg
		case filepath.IsAbs(arg) && filepath.Clean(arg) == arg && result.path == "" && result.command == "vm import":
			result.path = arg
		case arg == "--share-users" && result.command == "vm import" && !result.shareUsers:
			result.shareUsers = true
		case len(arg) > 0 && arg[0] != '-' && result.name == "" && result.command == "vm export":
			result.name = arg
		case filepath.IsAbs(arg) && filepath.Clean(arg) == arg && result.path == "" && result.command == "vm export":
			result.path = arg
		case filepath.IsAbs(arg) && filepath.Clean(arg) == arg && result.sourceDirectory == "" && result.command == "docker import":
			result.sourceDirectory = arg
		case len(arg) > 0 && arg[0] != '-' && result.name == "" && (result.command == "vm clone" || result.command == "vm rename" || result.command == "vm import"):
			result.name = arg
		case len(arg) > 0 && arg[0] != '-' && result.distro == "" && result.command == "vm create":
			result.distro = arg
		case len(arg) > 0 && arg[0] != '-' && result.name == "" && (result.command == "vm inspect" || result.command == "vm start" || result.command == "vm stop" || result.command == "vm restart" || result.command == "vm rm" || result.command == "vm logs" || result.command == "vm default" || result.command == "network inspect" || result.command == "network status"):
			result.name = arg
		case len(arg) > 0 && arg[0] != '-' && result.command == "system bundle" && result.path == "":
			result.path = arg
		default:
			return adminCommand{}, false
		}
	}
	if (result.command == "vm clone" || result.command == "vm rename") && (result.source == "" || result.name == "") || result.command == "vm rm" && result.name == "" ||
		result.command == "docker import" && result.sourceDirectory == "" ||
		(result.command == "vm export" || result.command == "vm import") && (result.name == "" || result.path == "") ||
		result.command == "network inspect" && result.name == "" {
		return adminCommand{}, false
	}
	if result.command == "vm create" && result.isolated && (result.shareUsers || len(result.shares) > 0) {
		return adminCommand{}, false
	}
	if result.command == "vm create" && result.isolated && result.network != "" {
		return adminCommand{}, false
	}
	if result.command == "vm create" && result.imageSHA256 != "" && !strings.HasPrefix(result.image, "https://") {
		return adminCommand{}, false
	}
	if (result.command == "config get" || result.command == "config set") && result.configKey == "" ||
		result.command == "config set" && result.configValue == "" {
		return adminCommand{}, false
	}
	return result, true
}

func isBuilderMutation(command string) bool {
	return command == "builder enable" || command == "builder disable" || command == "builder gc"
}

func isDockerMutation(command string) bool {
	_, _, ok := engineStateRequest(command)
	return ok
}

func isDNSMutation(command string) bool {
	return command == "dns enable" || command == "dns disable"
}

// Seams for the host resolver file; tests replace them.
var (
	resolverPath                   = machdns.ResolverPath
	resolverRunner  machdns.Runner = sudoRunner
	stdinIsTerminal                = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
)

// sudoRunner execs argv (already prefixed with /usr/bin/sudo). Stdout is
// discarded because tee echoes its input; stderr keeps sudo prompts visible.
func sudoRunner(ctx context.Context, argv []string, stdin []byte) error {
	command := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if stdin != nil {
		command.Stdin = bytes.NewReader(stdin)
	}
	command.Stderr = os.Stderr
	return command.Run()
}

// hostRunner returns the sudo runner when stdin is a terminal. Otherwise it
// returns a runner that records the commands it would have run, formatted for
// pasting into a shell, in the returned slice.
func hostRunner() (machdns.Runner, *[]string) {
	printed := new([]string)
	if stdinIsTerminal() {
		return resolverRunner, printed
	}
	return func(_ context.Context, argv []string, stdin []byte) error {
		line := shellJoin(argv)
		if stdin != nil {
			line = "printf '" + strings.ReplaceAll(string(stdin), "\n", "\\n") + "' | " + line + " >/dev/null"
		}
		*printed = append(*printed, line)
		return nil
	}, printed
}

// syncResolver applies the host resolver file after a DNS policy change.
// Without a terminal it prints the commands instead of prompting for sudo.
func syncResolver(ctx context.Context, enable bool, stderr io.Writer) int {
	run, printed := hostRunner()
	var err error
	if enable {
		err = machdns.InstallResolver(ctx, resolverPath, control.DNSAddress(), run)
	} else {
		err = machdns.RemoveResolver(ctx, resolverPath, run)
	}
	switch {
	case errors.Is(err, machdns.ErrForeignResolver):
		fmt.Fprintf(stderr, "%v; leaving it unchanged\n", err)
		return 0
	case err != nil:
		fmt.Fprintf(stderr, "host resolver: %v\n", err)
		return exitFailure
	case len(*printed) > 0:
		fmt.Fprintf(stderr, "Host resolver not changed (no terminal for sudo). Run:\n  %s\n", strings.Join(*printed, " && \\\n  "))
	}
	return 0
}

func shellJoin(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		if !strings.ContainsAny(arg, " '\"$\\`") {
			quoted[i] = arg
		}
	}
	return strings.Join(quoted, " ")
}

type dnsStatus struct {
	Enabled   bool   `json:"enabled"`
	Reachable bool   `json:"reachable"`
	Address   string `json:"address"`
	Resolver  string `json:"resolver"`
}

func runDNSStatus(ctx context.Context, client api.SystemServiceClient, asJSON bool, stdout, stderr io.Writer) int {
	response, err := client.GetConfig(ctx, &api.GetConfigRequest{Key: "dns.enabled"})
	if err != nil {
		fmt.Fprintln(stderr, status.Convert(err).Message())
		return exitCodeForError(err)
	}
	if len(response.GetEntries()) != 1 {
		fmt.Fprintln(stderr, "controller returned an incomplete DNS configuration")
		return exitFailure
	}
	enabled, err := strconv.ParseBool(response.GetEntries()[0].GetValue())
	if err != nil {
		fmt.Fprintln(stderr, "controller returned an invalid DNS configuration")
		return exitFailure
	}
	result := dnsStatus{Enabled: enabled, Address: control.DNSAddress(), Resolver: "unknown"}
	if state, rerr := machdns.ReadResolver(resolverPath, result.Address); rerr != nil {
		fmt.Fprintf(stderr, "host resolver: %v\n", rerr)
	} else {
		result.Resolver = string(state)
	}
	if enabled {
		err = machdns.Probe(ctx, result.Address)
		result.Reachable = err == nil
	}
	if writeErr := writeDNSStatus(stdout, result, asJSON); writeErr != nil {
		fmt.Fprintln(stderr, writeErr)
		return exitFailure
	}
	if err != nil {
		fmt.Fprintf(stderr, "DNS listener unavailable: %v\n", err)
		return exitUnavailable
	}
	return 0
}

func writeDNSStatus(out io.Writer, result dnsStatus, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	state, listener := "disabled", result.Address
	if result.Enabled {
		state = "enabled"
		listener = result.Address + " (unavailable)"
		if result.Reachable {
			listener = result.Address + " (reachable)"
		}
	}
	var resolver string
	switch machdns.ResolverState(result.Resolver) {
	case machdns.ResolverConfigured:
		resolver = "configured " + resolverPath
	case machdns.ResolverAbsent:
		resolver = "absent " + resolverPath
	case machdns.ResolverStale:
		resolver = "stale " + resolverPath
	case machdns.ResolverForeign:
		resolver = "foreign " + resolverPath
	default:
		resolver = "unknown"
	}
	next := ""
	if !result.Enabled {
		next = "machctl dns enable"
	}
	return block(out, field{"state", state}, field{"listener", listener}, field{"resolver", resolver}, field{"next", next})
}

func engineStateRequest(command string) (engine, desired string, ok bool) {
	desiredStates := map[string]string{
		"docker enable":  "enabled",
		"docker disable": "disabled",
		"docker start":   "running",
		"docker stop":    "stopped",
		"docker restart": "restarted",
	}
	desired, ok = desiredStates[command]
	return "docker", desired, ok
}

func printResponse(out io.Writer, response proto.Message, asJSON bool) error {
	if asJSON {
		data, err := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}).Marshal(response)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(json.RawMessage(data))
	}
	switch message := response.(type) {
	case *api.SetEngineStateResponse:
		operation := message.GetOperation()
		if operation.GetResource() == "container" {
			if operation.GetState() == "" {
				return errors.New("controller returned an incomplete operation")
			}
			_, err := fmt.Fprintf(out, "Apple container %s\n", operation.GetState())
			return err
		}
		return printOperation(out, operation)
	case *api.ImportDockerResponse:
		return printOperation(out, message.GetOperation())
	case *api.DockerLogsResponse:
		_, err := fmt.Fprint(out, message.GetText())
		return err
	case *api.Operation:
		return printOperation(out, message)
	case *api.StartMachineResponse:
		return printOperation(out, message.GetOperation())
	case *api.StopMachineResponse:
		return printOperation(out, message.GetOperation())
	case *api.CreateMachineResponse:
		return printOperation(out, message.GetOperation())
	case *api.CloneMachineResponse:
		return printOperation(out, message.GetOperation())
	case *api.RenameMachineResponse:
		return printOperation(out, message.GetOperation())
	case *api.ExportMachineResponse:
		return printOperation(out, message.GetOperation())
	case *api.ImportMachineResponse:
		return printOperation(out, message.GetOperation())
	case *api.DeleteMachineResponse:
		return printOperation(out, message.GetOperation())
	default:
		return fmt.Errorf("no human output formatter for %T", response)
	}
}

func printOperation(out io.Writer, operation *api.Operation) error {
	if operation == nil || operation.GetResource() == "" || operation.GetState() == "" {
		return errors.New("controller returned an incomplete operation")
	}
	_, err := fmt.Fprintf(out, "%s: %s\n", operation.GetResource(), operation.GetState())
	return err
}

func exitCodeForError(err error) int {
	switch status.Code(err) {
	case codes.InvalidArgument:
		return exitUsage
	case codes.NotFound:
		return exitNotFound
	case codes.AlreadyExists, codes.Aborted, codes.FailedPrecondition:
		return exitConflict
	case codes.Unavailable, codes.DeadlineExceeded, codes.Unimplemented:
		return exitUnavailable
	default:
		return exitFailure
	}
}

func stateRoot() (string, error) {
	if root := os.Getenv("MACH_HOME"); root != "" {
		return filepath.Abs(root)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".mach"), nil
}
