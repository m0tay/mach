package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/m0tay/mach/internal/applecontainer"
)

func runContainerSetup(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("machctl container setup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	source := flags.String("package", "", "verify a local copy of the pinned installer")
	verify := flags.Bool("verify-only", false, "verify the installer without requesting authorization")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return exitUsage
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return exitUsage
	}
	if err := applecontainer.Setup(ctx, *source, *verify, os.Stdin, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, err)
		if errors.Is(err, applecontainer.ErrUnavailable) {
			return exitUnavailable
		}
		return exitFailure
	}
	return 0
}

func runContainerDNS(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("machctl container dns", flag.ContinueOnError)
	flags.SetOutput(stderr)
	force := flags.Bool("force", false, "replace or remove a different default DNS domain")
	if len(args) == 0 || (args[0] != "enable" && args[0] != "disable") {
		fmt.Fprintln(stderr, "Usage: machctl container dns enable|disable [--force]")
		return exitUsage
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return exitUsage
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return exitUsage
	}
	path, err := applecontainer.ConfigPath()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	run, printed := hostRunner()
	// Tell ConfigureDNS when a command was only printed, so it neither
	// restarts the service nor claims the domain changed.
	sudo := func(ctx context.Context, argv []string, stdin []byte) error {
		before := len(*printed)
		if err := run(ctx, argv, stdin); err != nil {
			return err
		}
		if len(*printed) > before {
			return applecontainer.ErrPrinted
		}
		return nil
	}
	err = applecontainer.ConfigureDNS(ctx, args[0] == "enable", *force, path, sudo, stdout)
	if len(*printed) > 0 {
		fmt.Fprintf(stderr, "Apple DNS domain not changed (no terminal for sudo). Run:\n  %s\n", strings.Join(*printed, " && \\\n  "))
	}
	switch {
	case errors.Is(err, applecontainer.ErrUnavailable):
		fmt.Fprintln(stderr, err)
		return exitUnavailable
	case err != nil:
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	return 0
}
