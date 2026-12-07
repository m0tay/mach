package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestU2RunDispatchAndUsage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MACH_HOME", t.TempDir())
	for _, tc := range []struct {
		name, binary string
		args         []string
		code         int
		out, err     string
	}{
		{"machctl version", "machctl", []string{"version"}, 0, "machctl ", ""},
		{"machctl flag version", "machctl", []string{"--version"}, 0, "machctl ", ""},
		{"mach help", "mach", []string{"--help"}, 0, "Usage: mach", ""},
		{"machd bad args", "machd", []string{"unexpected"}, exitUsage, "", "Usage: machd"},
		{"unknown help", "other", []string{"--help"}, 0, "Usage: mach", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, err bytes.Buffer
			if got := run(context.Background(), tc.binary, tc.args, &out, &err); got != tc.code {
				t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", got, tc.code, out.String(), err.String())
			}
			if !strings.Contains(out.String(), tc.out) || !strings.Contains(err.String(), tc.err) {
				t.Fatalf("stdout=%q stderr=%q, want substrings %q and %q", out.String(), err.String(), tc.out, tc.err)
			}
		})
	}
}

func TestU2RunAdminUsageAndHelp(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
		out  string
		err  string
	}{
		{nil, exitUsage, "", "machctl"},
		{[]string{"--help"}, 0, "Usage:", ""},
		{[]string{"help"}, 0, "Usage:", ""},
		{[]string{"help", "vm"}, 0, "vm create", ""},
		{[]string{"vm", "--help"}, 0, "vm create", ""},
		{[]string{"vm", "create", "--help"}, 0, "vm create DISTRO", ""},
		{[]string{"bogus"}, exitUsage, "", `unknown command "bogus"`},
		{[]string{"vm", "bogus"}, exitUsage, "", `unknown command "bogus"`},
		{[]string{"vm", "create"}, exitUsage, "", "expected DISTRO"},
		{[]string{"config", "get"}, exitUsage, "", "expected KEY"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var out, err bytes.Buffer
			if got := runAdmin(context.Background(), tc.args, &out, &err); got != tc.code {
				t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", got, tc.code, out.String(), err.String())
			}
			if !strings.Contains(out.String(), tc.out) || !strings.Contains(err.String(), tc.err) {
				t.Fatalf("stdout=%q stderr=%q, want %q and %q", out.String(), err.String(), tc.out, tc.err)
			}
		})
	}
}

func TestU2ParseAdminCommands(t *testing.T) {
	valid := []struct {
		args []string
		want func(adminCommand) bool
	}{
		{[]string{"vm", "ls", "--system", "--json"}, func(c adminCommand) bool { return c.system && c.json }},
		{[]string{"vm", "inspect", "dev", "--json"}, func(c adminCommand) bool { return c.name == "dev" && c.json }},
		{[]string{"vm", "create", "debian", "--name", "dev", "--image", "/tmp/i", "--cpus", "2", "--memory", "1024", "--disk", "8", "--isolated"}, func(c adminCommand) bool {
			return c.distro == "debian" && c.name == "dev" && c.image == "/tmp/i" && c.cpus == 2 && c.memory == 1024 && c.disk == 8 && c.isolated
		}},
		{[]string{"vm", "export", "dev", "/tmp/disk"}, func(c adminCommand) bool { return c.name == "dev" && c.path == "/tmp/disk" }},
		{[]string{"vm", "import", "/tmp/disk", "dev", "--share-users"}, func(c adminCommand) bool { return c.path == "/tmp/disk" && c.name == "dev" && c.shareUsers }},
		{[]string{"docker", "logs", "--lines", "12"}, func(c adminCommand) bool { return c.lines == 12 }},
		{[]string{"system", "logs", "--file", "client", "--level", "warn", "--request", "r1", "--since", "2m", "--lines", "4", "--follow"}, func(c adminCommand) bool {
			return c.file == "client" && c.level == "warn" && c.request == "r1" && c.since == 2*time.Minute && c.lines == 4 && c.follow
		}},
		{[]string{"system", "migrate", "--rollback"}, func(c adminCommand) bool { return c.rollback }},
		{[]string{"vm", "logs", "dev", "--console"}, func(c adminCommand) bool { return c.name == "dev" && c.console }},
		{[]string{"config", "set", "key", "value"}, func(c adminCommand) bool { return c.configKey == "key" && c.configValue == "value" }},
	}
	for _, tc := range valid {
		got, ok := parseAdminCommand(tc.args)
		if !ok || !tc.want(got) {
			t.Errorf("parse(%q) = %#v, %v", tc.args, got, ok)
		}
	}
	invalid := []string{
		"vm ls --json extra", "vm create debian --cpus 0", "vm create debian --memory nope", "vm create debian --unknown",
		"docker logs --lines 10001", "docker logs --lines nope", "system logs --file nope", "system logs --level nope",
		"system logs --since -1s", "vm logs dev --follow --previous", "vm import relative dev", "vm export dev relative",
		"config set key", "config get key extra", "vm rm --force", "vm default one two", "unknown status",
	}
	for _, input := range invalid {
		if got, ok := parseAdminCommand(strings.Fields(input)); ok {
			t.Errorf("parse accepted %q as %#v", input, got)
		}
	}
}

func TestU2AdminCommandTimeouts(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    time.Duration
	}{
		{"vm clone", 15 * time.Minute}, {"vm create", 15 * time.Minute},
		{"docker enable", 25 * time.Minute}, {"docker start", 25 * time.Minute},
		{"docker disable", 5 * time.Minute}, {"docker stop", 5 * time.Minute}, {"docker restart", 5 * time.Minute},
		{"vm start", 5 * time.Minute}, {"vm restart", 5 * time.Minute}, {"docker import", 10 * time.Minute},
		{"vm export", 10 * time.Minute}, {"vm import", 10 * time.Minute}, {"container start", 90 * time.Second},
		{"container stop", 90 * time.Second}, {"vm stop", 75 * time.Second}, {"container status", 20 * time.Second},
		{"container doctor", 20 * time.Second}, {"vm ls", 5 * time.Second},
	} {
		if got := adminCommandTimeout(tc.command); got != tc.want {
			t.Errorf("%s timeout = %s, want %s", tc.command, got, tc.want)
		}
	}
}

func TestU2PrintResponseJSONAndText(t *testing.T) {
	op := &api.Operation{Resource: "dev", State: "running"}
	responses := []proto.Message{
		&api.Operation{Resource: "dev", State: "running"}, &api.SetEngineStateResponse{Operation: op},
		&api.ImportDockerResponse{Operation: op}, &api.StartMachineResponse{Operation: op},
		&api.StopMachineResponse{Operation: op}, &api.CreateMachineResponse{Operation: op},
		&api.CloneMachineResponse{Operation: op}, &api.RenameMachineResponse{Operation: op},
		&api.ExportMachineResponse{Operation: op}, &api.ImportMachineResponse{Operation: op},
		&api.DeleteMachineResponse{Operation: op}, &api.DockerLogsResponse{Text: "log\n"},
		&api.SetEngineStateResponse{Operation: &api.Operation{Resource: "container", State: "running"}},
	}
	for _, response := range responses {
		var text bytes.Buffer
		if err := printResponse(&text, response, false); err != nil || text.Len() == 0 {
			t.Errorf("text %T = %q, %v", response, text.String(), err)
		}
		var data bytes.Buffer
		if err := printResponse(&data, response, true); err != nil || !strings.HasSuffix(data.String(), "\n") {
			t.Errorf("json %T = %q, %v", response, data.String(), err)
		}
	}
	for _, response := range []proto.Message{&api.Operation{}, &api.SetEngineStateResponse{}, &api.CloneMachineResponse{}} {
		if err := printResponse(io.Discard, response, false); err == nil {
			t.Errorf("incomplete %T unexpectedly succeeded", response)
		}
	}
}

func TestU2ExitCodeMapping(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		want int
	}{
		{codes.OK, exitFailure}, {codes.InvalidArgument, exitUsage}, {codes.NotFound, exitNotFound},
		{codes.AlreadyExists, exitConflict}, {codes.Aborted, exitConflict}, {codes.FailedPrecondition, exitConflict},
		{codes.Unavailable, exitUnavailable}, {codes.DeadlineExceeded, exitUnavailable}, {codes.Unimplemented, exitUnavailable},
		{codes.Internal, exitFailure},
	} {
		if got := exitCodeForError(status.Error(tc.code, "fixture")); got != tc.want {
			t.Errorf("%s = %d, want %d", tc.code, got, tc.want)
		}
	}
	if got := exitCodeForError(errors.New("plain")); got != exitFailure {
		t.Errorf("plain error = %d", got)
	}
}
