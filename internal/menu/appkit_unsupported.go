//go:build !darwin

package menu

import (
	"context"
	"errors"
)

var ErrAppKitUnavailable = errors.New("Mach menu requires macOS AppKit")

func RunAppKit(context.Context, Source) error { return ErrAppKitUnavailable }
