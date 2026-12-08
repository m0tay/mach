package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/m0tay/mach/internal/networkhelper"
)

var effectiveUID = os.Geteuid
var loadConfig = networkhelper.LoadConfig
var makeServer = func(config networkhelper.Config) (*networkhelper.Server, error) {
	return networkhelper.NewServer(config)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("mach-networkd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "root-owned JSON network configuration")
	check := fs.Bool("check", false, "validate configuration and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *configPath == "" {
		return errors.New("--config is required")
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	config, err := loadConfig(*configPath)
	if err != nil {
		return err
	}
	if *check {
		_, _ = fmt.Fprintf(stderr, "network config %s is valid\n", *configPath)
		return nil
	}
	if effectiveUID() != 0 {
		return errors.New("mach-networkd must run as root")
	}
	server, err := makeServer(config)
	if err != nil {
		return err
	}
	defer server.Close()
	return server.ListenAndServe(ctx)
}
