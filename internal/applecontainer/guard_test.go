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
	code := m.Run()
	installerRunner = old
	os.Exit(code)
}
