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
		if err != nil || string(result) != "restart\n" {
			t.Fatalf("Bash vm completion: %q, %v", result, err)
		}
	}
}

func TestPublicCommandMetadataDrivesUsageAndCompletion(t *testing.T) {
	for _, command := range publicAdminCommands {
		if command.usage != "" && !strings.Contains(adminUsage, command.usage) {
			t.Errorf("usage omitted %q", command.usage)
		}
		for _, shell := range []string{"bash", "fish", "zsh"} {
			script := completionScript(shell)
			if !strings.Contains(script, command.group) || command.verb != "" && !strings.Contains(script, command.verb) {
				t.Errorf("%s completion omitted %s %s", shell, command.group, command.verb)
			}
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
