//go:build !linux

package main

import (
	"context"
	"errors"
	"io"
)

func serveGuest(context.Context, []string, io.Writer) error {
	return errors.New("mach-agent requires a Linux guest")
}
