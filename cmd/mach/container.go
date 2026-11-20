package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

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
