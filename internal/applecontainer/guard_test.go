package applecontainer

import (
	"context"
	"io"
	"os"
	"os/user"
	"testing"
)

func TestMain(m *testing.M) {
	if current, err := user.Current(); err == nil && os.Getenv("HOME") == current.HomeDir {
		panic("host side effect in test: real HOME")
	}
	old := installerRunner
	installerRunner = func(context.Context, io.Reader, io.Writer, io.Writer, string) error {
		panic("host side effect in test: installer")
	}
	// The real container CLI can start or stop the user's Apple container
	// service; tests must swap in their own fakes.
	executableFinder = func() (string, error) { panic("host side effect in test: container executable lookup") }
	containerRunner = func(string) func(context.Context, ...string) ([]byte, error) {
		panic("host side effect in test: container CLI")
	}
	installerCommandRunner = func(context.Context, string, ...string) ([]byte, error) {
		panic("host side effect in test: pkgutil/spctl")
	}
	code := m.Run()
	installerRunner = old
	os.Exit(code)
}
