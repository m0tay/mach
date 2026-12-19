package main

import (
	"bytes"
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/tui"
)

type fakeCompletionSource struct {
	machines []completionMachine
	config   []completionConfigEntry
}

func (f fakeCompletionSource) Machines(context.Context) ([]completionMachine, error) {
	return f.machines, nil
}
func (f fakeCompletionSource) Config(context.Context) ([]completionConfigEntry, error) {
	return f.config, nil
}

func completionValues(got []tui.Completion) []string {
	values := make([]string, len(got))
	for i := range got {
		values[i] = got[i].Value
	}
	return values
}

func TestCompleteMachctl(t *testing.T) {
	source := fakeCompletionSource{
		machines: []completionMachine{{Name: "dev", State: "running"}, {Name: "mach-system", State: "stopped", System: true}},
		config:   []completionConfigEntry{{Key: "dns.enabled", Value: "true"}},
	}
	tests := []struct {
		args []string
		want []string
	}{
		{[]string{""}, []string{"vm", "docker", "builder", "k8s", "network", "dns", "config", "system", "container", "skill", "completion", "onboarding", "version", "help", "--help"}},
		{[]string{"v"}, []string{"vm", "version"}},
		{[]string{"vm", ""}, []string{"create", "ls", "inspect", "start", "stop", "restart", "rm", "default", "logs", "run", "clone", "rename", "upload", "download", "export", "import"}},
		{[]string{"builder", ""}, []string{"enable", "disable", "status", "gc"}},
		{[]string{"vm", "create", "--"}, []string{"--name", "--image", "--image-sha256", "--cpus", "--memory", "--disk", "--isolated", "--network", "--share-users", "--share", "--json", "--help"}},
		{[]string{"vm", "create", "--name", ""}, nil},
		{[]string{"vm", "create", ""}, []string{"debian", "ubuntu", "fedora", "nixos", "arch"}},
		{[]string{"vm", "stop", ""}, []string{"dev"}},
		{[]string{"vm", "rm", "dev", "--"}, []string{"--force", "--json", "--help"}},
		{[]string{"vm", "stop", "dev", "--"}, []string{"--force", "--help"}},
		{[]string{"vm", "logs", "--follow", "--"}, []string{"--console", "--json", "--help"}},
		{[]string{"config", "get", ""}, []string{"dns.enabled"}},
		{[]string{"builder", "status", "--"}, []string{"--json", "--help"}},
		{[]string{"completion", ""}, []string{"bash", "fish", "zsh"}},
		{[]string{"help", ""}, []string{"vm", "docker", "builder", "k8s", "network", "dns", "config", "system", "container", "skill", "completion", "onboarding", "version"}},
	}
	for _, test := range tests {
		got := completionValues(completeMachctl(t.Context(), source, test.args))
		if !slices.Equal(got, test.want) {
			t.Errorf("complete(%q) = %v, want %v", test.args, got, test.want)
		}
	}
}

func TestMachctlUsageAndHiddenCompletion(t *testing.T) {
	if got := machctlUsage([]string{"vm", "create", ""}); got != "machctl vm create [DISTRO] [--name NAME] [--image PATH|URL [--image-sha256 HEX]] [--cpus N] [--memory MIB] [--disk GIB] [--isolated | --network NAME] [--share-users] [--share PATH[:ro]]..." {
		t.Fatalf("usage = %q", got)
	}
	for _, args := range [][]string{{"vm"}, {"vm", ""}, {"vm", "cre"}} {
		if got := machctlUsage(args); got != "" {
			t.Fatalf("usage(%q) = %q, want none until the verb is complete", args, got)
		}
	}
	if strings.Contains(adminUsageFor(styler{}), "__complete") || strings.Contains(completionScript("bash"), "__complete") == false {
		t.Fatal("hidden completion visibility mismatch")
	}
	var out, errOut bytes.Buffer
	if code := run(t.Context(), "machctl", []string{"__complete", "vm", "create", "--"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "--name\tVM name\n") {
		t.Fatalf("__complete: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

func TestCompletionScriptsParse(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		path, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		if shell == "fish" {
			continue
		}
		cmd := exec.Command(path, "-n")
		cmd.Stdin = strings.NewReader(completionScript(shell))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s -n: %v: %s", shell, err, output)
		}
	}
}

func TestTUIShellCommandUsesArguments(t *testing.T) {
	command := tuiShell(nil).Command([]string{"vm", "stop", "name with spaces"})
	if !slices.Equal(command.Args, []string{"machctl", "vm", "stop", "name with spaces"}) || !slices.Contains(command.Env, "NO_COLOR=1") {
		t.Fatalf("command = %#v", command.Args)
	}
}
