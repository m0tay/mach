package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type p1SystemClient struct {
	api.SystemServiceClient
	response *api.GetConfigResponse
	err      error
}

func (c p1SystemClient) GetConfig(context.Context, *api.GetConfigRequest, ...grpc.CallOption) (*api.GetConfigResponse, error) {
	return c.response, c.err
}

func TestP1RunWithLoggingDispatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MACH_HOME", t.TempDir())
	for _, tc := range []struct {
		name string
		args []string
		code int
		out  string
		err  string
	}{
		{"version", []string{"--version"}, 0, "machctl ", ""},
		{"help", []string{"--help"}, 0, "Usage: mach", ""},
		{"bad daemon args", []string{"bad"}, exitUsage, "", "Usage: machd"},
		{"fixture without home", []string{"--fixture-workers"}, exitUsage, "", "requires MACH_HOME"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			name := "other"
			if tc.name == "version" {
				name = "machctl"
			}
			if tc.name == "bad daemon args" || tc.name == "fixture without home" {
				name = "machd"
			}
			if tc.name == "fixture without home" {
				t.Setenv("MACH_HOME", "")
			}
			code := runWithLogging(context.Background(), name, tc.args, &out, &stderr, timeP1(), "", "")
			if code != tc.code || !strings.Contains(out.String(), tc.out) || !strings.Contains(stderr.String(), tc.err) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
			}
		})
	}
	if got := runWithLogging(context.Background(), "machctl", []string{"version"}, io.Discard, io.Discard, timeP1(), "", ""); got != 0 {
		t.Fatalf("machctl version = %d", got)
	}
}

func TestP1MachdFixtureValidation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "missing")
	t.Setenv("MACH_HOME", root)
	var out, stderr bytes.Buffer
	if code := runWithLogging(context.Background(), "machd", []string{"--fixture-workers"}, &out, &stderr, timeP1(), "", ""); code != exitUsage || !strings.Contains(stderr.String(), "fixture state directory must exist") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	// The probe only reads Virtualization.framework limits: supported hosts
	// report them, sandboxed or unsupported ones exit unavailable.
	out.Reset()
	stderr.Reset()
	code := runWithLogging(context.Background(), "machd", []string{"worker-probe"}, &out, &stderr, timeP1(), "", "")
	switch {
	case code == 0 && strings.Contains(out.String(), `"maximum_cpus"`):
	case code == exitUnavailable && strings.Contains(stderr.String(), "unsupported"):
	default:
		t.Fatalf("worker probe code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func timeP1() time.Time { return time.Unix(0, 0) }

func TestP1RestartMachineGuards(t *testing.T) {
	for _, tc := range []struct {
		name    string
		machine *api.Machine
		code    codes.Code
	}{
		{"missing id", &api.Machine{}, codes.Internal},
		{"system", &api.Machine{Id: "sys", System: true}, codes.FailedPrecondition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &p1RestartClient{machine: tc.machine}
			_, err := restartMachine(t.Context(), client, "x")
			if status.Code(err) != tc.code {
				t.Fatalf("error=%v, code=%v", err, status.Code(err))
			}
		})
	}
}

type p1RestartClient struct {
	api.MachineServiceClient
	machine *api.Machine
}

func (c *p1RestartClient) GetMachine(context.Context, *api.GetMachineRequest, ...grpc.CallOption) (*api.GetMachineResponse, error) {
	return &api.GetMachineResponse{Machine: c.machine}, nil
}

func TestP1DNSStatusErrors(t *testing.T) {
	oldPath := resolverPath
	resolverPath = filepath.Join(t.TempDir(), "resolver")
	t.Cleanup(func() { resolverPath = oldPath })
	for _, tc := range []struct {
		name     string
		response *api.GetConfigResponse
		err      error
		code     int
		want     string
	}{
		{"rpc error", nil, status.Error(codes.NotFound, "missing"), exitNotFound, "missing"},
		{"incomplete", &api.GetConfigResponse{}, nil, exitFailure, "incomplete DNS"},
		{"invalid", &api.GetConfigResponse{Entries: []*api.ConfigEntry{{Value: "maybe"}}}, nil, exitFailure, "invalid DNS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := runDNSStatus(t.Context(), p1SystemClient{response: tc.response, err: tc.err}, false, &out, &stderr)
			if code != tc.code || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
			}
		})
	}
}

func TestP1SyncResolverRunnerErrors(t *testing.T) {
	oldPath, oldRunner, oldTerminal := resolverPath, resolverRunner, stdinIsTerminal
	t.Cleanup(func() { resolverPath, resolverRunner, stdinIsTerminal = oldPath, oldRunner, oldTerminal })
	resolverPath = filepath.Join(t.TempDir(), "resolver", "mach.local")
	stdinIsTerminal = func() bool { return true }
	resolverRunner = func(context.Context, []string, []byte) error { return errors.New("runner failed") }
	var stderr bytes.Buffer
	if code := syncResolver(t.Context(), true, &stderr); code != exitFailure || !strings.Contains(stderr.String(), "host resolver:") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestP1StateRoot(t *testing.T) {
	t.Setenv("MACH_HOME", filepath.Join(t.TempDir(), "mach"))
	got, err := stateRoot()
	if err != nil || got != filepath.Join(os.Getenv("MACH_HOME")) {
		t.Fatalf("MACH_HOME root=%q err=%v", got, err)
	}
	t.Setenv("MACH_HOME", "")
	t.Setenv("HOME", t.TempDir())
	got, err = stateRoot()
	if err != nil || got != filepath.Join(os.Getenv("HOME"), ".mach") {
		t.Fatalf("HOME root=%q err=%v", got, err)
	}
}
