package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"math"

	"github.com/m0tay/mach/internal/guest"
)

func serveGuest(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("mach-agent", flag.ContinueOnError)
	flags.SetOutput(stderr)
	port := flags.Uint64("port", uint64(guest.Port), "Virtio socket port")
	machine := flags.String("machine-id", "", "machine identifier")
	user := flags.String("user", "", "default guest user")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *port < 1024 || *port >= math.MaxUint32 || *machine == "" || *user == "" {
		return errors.New("provide --machine-id and --user and a valid Virtio socket port")
	}
	return guest.Listen(ctx, uint32(*port), *machine, *user)
}
