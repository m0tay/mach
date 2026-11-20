package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/version"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	exitFailure     = 1
	exitUsage       = 2
	exitNotFound    = 3
	exitConflict    = 4
	exitUnavailable = 5
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, filepath.Base(os.Args[0]), os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, name string, args []string, stdout, stderr io.Writer) int {
	if name != "machd" && len(args) == 1 && (args[0] == "--version" || name == "machctl" && args[0] == "version") {
		fmt.Fprintf(stdout, "%s %s\n", name, version.Version)
		return 0
	}
	switch name {
	case "machctl":
		return runAdmin(ctx, args, stdout, stderr)
	case "machd":
		if len(args) != 0 {
			fmt.Fprintln(stderr, "Usage: machd")
			return exitUsage
		}
		root, err := stateRoot()
		if err == nil {
			err = control.Serve(ctx, root)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitFailure
		}
		return 0
	default:
		if slices.Equal(args, []string{"--help"}) || slices.Equal(args, []string{"-h"}) {
			fmt.Fprintln(stdout, "Usage: mach [-m MACHINE] [-u USER] [-C DIRECTORY] [-e KEY[=VALUE]] [--] [COMMAND...]")
			return 0
		}
		fmt.Fprintln(stderr, "guest execution is unavailable in this Go build")
		return exitUnavailable
	}
}

func runAdmin(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: machctl system status | vm ls [--system] | vm inspect [MACHINE] | version\nRead commands accept --json."
	if len(args) == 0 || slices.Equal(args, []string{"--help"}) || slices.Equal(args, []string{"-h"}) {
		fmt.Fprintln(stdout, usage)
		return 0
	}

	readArgs, ok := parseReadCommand(args)
	if !ok {
		fmt.Fprintln(stderr, usage)
		return exitUsage
	}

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

	request, cancel := context.WithTimeout(ctx, control.RequestTimeout)
	defer cancel()
	var response proto.Message
	switch readArgs.command {
	case "system status":
		response, err = api.NewSystemServiceClient(conn).Status(request, &api.StatusRequest{})
	case "vm ls":
		response, err = api.NewMachineServiceClient(conn).ListMachines(request,
			&api.ListMachinesRequest{IncludeSystem: readArgs.system})
	case "vm inspect":
		response, err = api.NewMachineServiceClient(conn).GetMachine(request,
			&api.GetMachineRequest{Name: readArgs.name})
	}
	if err != nil {
		fmt.Fprintln(stderr, status.Convert(err).Message())
		switch status.Code(err) {
		case codes.InvalidArgument:
			return exitUsage
		case codes.NotFound:
			return exitNotFound
		case codes.AlreadyExists, codes.Aborted:
			return exitConflict
		case codes.Unavailable, codes.DeadlineExceeded, codes.Unimplemented:
			return exitUnavailable
		default:
			return exitFailure
		}
	}
	if err := printResponse(stdout, response, readArgs.json); err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	return 0
}

type readCommand struct {
	command string
	json    bool
	system  bool
	name    string
}

func parseReadCommand(args []string) (readCommand, bool) {
	if len(args) < 2 {
		return readCommand{}, false
	}
	result := readCommand{command: args[0] + " " + args[1]}
	switch result.command {
	case "system status", "vm ls", "vm inspect":
	default:
		return readCommand{}, false
	}
	for _, arg := range args[2:] {
		switch {
		case arg == "--json" && !result.json:
			result.json = true
		case arg == "--system" && !result.system && result.command == "vm ls":
			result.system = true
		case len(arg) > 0 && arg[0] != '-' && result.name == "" && result.command == "vm inspect":
			result.name = arg
		default:
			return readCommand{}, false
		}
	}
	return result, true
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
	case *api.StatusResponse:
		_, err := fmt.Fprintf(out, "machd %s (%s)\n", message.GetVersion(), message.GetState())
		return err
	case *api.GetMachineResponse:
		m := message.GetMachine()
		_, err := fmt.Fprintf(out, "%s\t%s\t%s\t%d CPUs\t%d MiB\t%d GiB\n",
			m.GetName(), m.GetDistro(), m.GetState(), m.GetCpus(), m.GetMemoryMib(), m.GetDiskGib())
		return err
	case *api.ListMachinesResponse:
		for _, m := range message.GetMachines() {
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s\n", m.GetName(), m.GetDistro(), m.GetState()); err != nil {
				return err
			}
		}
	}
	return nil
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
