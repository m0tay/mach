package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestAdminCompletion(t *testing.T) {
	for _, shell := range []string{"bash", "fish", "zsh"} {
		var out, diagnostics bytes.Buffer
		code := run(t.Context(), "machctl", []string{"completion", shell}, &out, &diagnostics)
		if code != 0 || diagnostics.Len() != 0 || !strings.Contains(out.String(), "restart") || !strings.Contains(out.String(), "clone") {
			t.Fatalf("%s completion: exit=%d out=%q diagnostics=%q", shell, code, out.String(), diagnostics.String())
		}
		if strings.Contains(out.String(), "tui") {
			t.Fatalf("%s completion advertised removed tui command", shell)
		}
		if shell != "bash" {
			continue
		}
		script := out.String() + `
COMP_WORDS=(machctl vm re)
COMP_CWORD=2
_machctl_complete
printf '%s\n' "${COMPREPLY[@]}"
`
		result, err := exec.CommandContext(t.Context(), "bash", "-c", script).CombinedOutput()
		if err != nil || string(result) != "rename\nrestart\n" {
			t.Fatalf("Bash vm completion: %q, %v", result, err)
		}
	}
}

func TestAdminHelpAndRemovedTUI(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), "machctl", args, &stdout, &stderr); code != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "interactive dashboard") {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
		}
	}
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), "machctl", []string{"tui"}, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), `unknown command "tui"`) {
		t.Fatalf("removed tui: exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestPublicCommandMetadataDrivesUsageAndCompletion(t *testing.T) {
	for _, command := range publicAdminCommands {
		if command.usage != "" {
			overview := command.usage
			if command.short != "" {
				overview = command.short
			}
			if !strings.Contains(adminUsage, overview) {
				t.Errorf("overview omitted %q", overview)
			}
			if help, ok := adminCommandHelp([]string{command.group, "--help"}); !ok || !strings.Contains(help, command.usage) {
				t.Errorf("group help omitted %q", command.usage)
			}
		}
		for _, shell := range []string{"bash", "fish", "zsh"} {
			script := completionScript(shell)
			if !strings.Contains(script, command.group) || command.verb != "" && !strings.Contains(script, command.verb) {
				t.Errorf("%s completion omitted %s %s", shell, command.group, command.verb)
			}
		}
	}
	for _, line := range strings.Split(adminUsage, "\n") {
		if len(line) >= 80 {
			t.Errorf("overview line is %d columns: %q", len(line), line)
		}
	}
	if strings.Contains(adminUsage, "docker relay") {
		t.Fatal("fixture-only docker relay was advertised")
	}
	for _, shell := range []string{"bash", "fish", "zsh"} {
		if strings.Contains(completionScript(shell), "relay") {
			t.Fatalf("%s completion advertised fixture-only docker relay", shell)
		}
	}
}

func TestAdminCommandHelpUsesPublicMetadata(t *testing.T) {
	for _, test := range []struct {
		args   []string
		want   []string
		absent string
	}{
		{[]string{"help", "vm"}, []string{"machctl vm create", "machctl vm clone", "machctl vm run"}, "system status"},
		{[]string{"vm", "--help"}, []string{"machctl vm create", "machctl vm upload"}, "docker relay"},
		{[]string{"vm", "create", "--help"}, []string{"machctl vm create DISTRO [--name NAME]", "--isolated]"}, "machctl vm clone"},
		{[]string{"help"}, []string{"machctl system status", "completion bash|fish|zsh"}, "docker relay"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), "machctl", test.args, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("%v: exit=%d stderr=%q", test.args, code, stderr.String())
		}
		for _, want := range test.want {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%v: help omitted %q: %q", test.args, want, stdout.String())
			}
		}
		if test.absent != "" && strings.Contains(stdout.String(), test.absent) {
			t.Errorf("%v: help unexpectedly included %q: %q", test.args, test.absent, stdout.String())
		}
	}
}
