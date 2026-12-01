// Package dockercontext manages the single Docker CLI context owned by Mach.
package dockercontext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

const (
	Name        = "mach"
	Description = "io.machvm.owner=mach-go-v1"
)

// ErrNotFound must be returned by a Runner when `docker context inspect mach`
// reports that the context does not exist. Other command failures are retained.
var ErrNotFound = errors.New("Docker context not found")

var ErrForeign = errors.New("Docker context is not owned by Mach")

// Runner executes Docker CLI arguments without changing the current context.
type Runner interface {
	Run(context.Context, ...string) ([]byte, error)
}

type inspectedContext struct {
	Name     string `json:"Name"`
	Metadata struct {
		Description string `json:"Description"`
	} `json:"Metadata"`
	Endpoints map[string]struct {
		Host string `json:"Host"`
	} `json:"Endpoints"`
}

// Ensure creates or updates Mach's context to use socket. A context named
// "mach" without Mach's exact ownership marker is never modified.
func Ensure(ctx context.Context, runner Runner, socket string) error {
	host, err := socketHost(socket)
	if err != nil {
		return err
	}
	current, err := inspect(ctx, runner)
	if errors.Is(err, ErrNotFound) {
		_, err = runner.Run(ctx, "context", "create", Name, "--description", Description, "--docker", "host="+host)
		return commandError("create", err)
	}
	if err != nil {
		return err
	}
	if !owned(current) {
		return fmt.Errorf("%w: refuse to replace foreign Docker context %q", ErrForeign, Name)
	}
	endpoint, ok := current.Endpoints["docker"]
	if current.Name == Name && ok && endpoint.Host == host {
		return nil
	}
	_, err = runner.Run(ctx, "context", "update", Name, "--description", Description, "--docker", "host="+host)
	return commandError("update", err)
}

// Remove deletes Mach's context. A missing context is already removed, and a
// foreign context named "mach" is preserved.
func Remove(ctx context.Context, runner Runner) error {
	current, err := inspect(ctx, runner)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !owned(current) {
		return fmt.Errorf("%w: refuse to remove foreign Docker context %q", ErrForeign, Name)
	}
	_, err = runner.Run(ctx, "context", "rm", Name)
	return commandError("remove", err)
}

func inspect(ctx context.Context, runner Runner) (inspectedContext, error) {
	if runner == nil {
		return inspectedContext{}, errors.New("Docker context runner is required")
	}
	data, err := runner.Run(ctx, "context", "inspect", Name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return inspectedContext{}, ErrNotFound
		}
		return inspectedContext{}, commandError("inspect", err)
	}
	var values []inspectedContext
	if err := json.Unmarshal(data, &values); err != nil {
		return inspectedContext{}, fmt.Errorf("decode Docker context %q: %w", Name, err)
	}
	if len(values) != 1 || values[0].Name != Name {
		return inspectedContext{}, fmt.Errorf("Docker context inspect returned an unexpected context")
	}
	return values[0], nil
}

func owned(value inspectedContext) bool {
	return value.Name == Name && value.Metadata.Description == Description
}

func socketHost(socket string) (string, error) {
	if socket == "" || !filepath.IsAbs(socket) || filepath.Clean(socket) != socket || strings.ContainsRune(socket, '\x00') {
		return "", errors.New("Docker socket must be a clean absolute path")
	}
	return "unix://" + socket, nil
}

func commandError(action string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("Docker context %s: %w", action, err)
}
