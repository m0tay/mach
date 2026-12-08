package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/m0tay/mach/internal/networkhelper"
)

func TestRunRequiresConfig(t *testing.T) {
	if err := run(context.Background(), nil, &bytes.Buffer{}); err == nil {
		t.Fatal("missing config accepted")
	}
}

func TestRunCheckDoesNotRequireRoot(t *testing.T) {
	oldLoad, oldUID := loadConfig, effectiveUID
	defer func() { loadConfig, effectiveUID = oldLoad, oldUID }()
	loadConfig = func(string) (networkhelper.Config, error) {
		return networkhelper.Config{Version: 1, UID: 501, Socket: "/tmp/x", Networks: []networkhelper.Network{{Name: "dev", Identity: "dev", Mode: "bridged", BridgeInterface: "en0", MTU: 1500, Healthy: true}}}, nil
	}
	effectiveUID = func() int { return 501 }
	var out bytes.Buffer
	if err := run(context.Background(), []string{"--config", "ignored", "--check"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		t.Fatal("check produced no diagnostic")
	}
}

func TestRunRefusesNonRootBeforeServing(t *testing.T) {
	oldLoad, oldUID, oldMake := loadConfig, effectiveUID, makeServer
	defer func() { loadConfig, effectiveUID, makeServer = oldLoad, oldUID, oldMake }()
	loadConfig = func(string) (networkhelper.Config, error) { return networkhelper.Config{}, nil }
	effectiveUID = func() int { return 501 }
	makeServer = func(networkhelper.Config) (*networkhelper.Server, error) {
		return nil, errors.New("must not construct")
	}
	if err := run(context.Background(), []string{"--config", "ignored"}, &bytes.Buffer{}); err == nil {
		t.Fatal("non-root serve accepted")
	}
}

var _ = os.ErrNotExist
