package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/tui"
)

func noEnv(string) string { return "" }

func TestSetupNeeded(t *testing.T) {
	root := t.TempDir()
	if !setupNeeded(root, noEnv) {
		t.Fatal("empty root must need setup")
	}
	if setupNeeded(root, func(k string) string { return map[string]string{"MACH_NO_ONBOARDING": "1"}[k] }) {
		t.Fatal("MACH_NO_ONBOARDING=1 must suppress onboarding")
	}
	if setupNeeded(root, func(k string) string { return map[string]string{"CI": "true"}[k] }) {
		t.Fatal("CI must suppress onboarding")
	}
	if err := os.MkdirAll(filepath.Join(root, "machines", "mach-system"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !setupNeeded(root, noEnv) {
		t.Fatal("only the system VM must still need setup")
	}
	if err := os.MkdirAll(filepath.Join(root, "machines", "dev"), 0o700); err != nil {
		t.Fatal(err)
	}
	if setupNeeded(root, noEnv) {
		t.Fatal("an existing user VM means the root is already in use")
	}
	other := t.TempDir()
	if err := markSetup(other, setupMarkerDone); err != nil || setupNeeded(other, noEnv) {
		t.Fatalf("marker must end the offer: %v", err)
	}
}

func TestManagedSettings(t *testing.T) {
	root := t.TempDir()
	if managedSettings(root) != nil {
		t.Fatal("no file means nothing is managed")
	}
	if err := os.WriteFile(filepath.Join(root, setupManagedFile), []byte("rosetta\ndefault_cpus\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := managedSettings(root); !got["rosetta"] || !got["default_cpus"] || got["share_users"] {
		t.Fatalf("managed = %v", got)
	}
}

func TestSetupSteps(t *testing.T) {
	current := builtinSetupDefaults()
	chosen := current
	chosen.Distro, chosen.CPUs, chosen.ShareUsers, chosen.Rosetta = "ubuntu", 4, true, false
	chosen.DNS, chosen.Docker = true, true
	settings, after := setupSteps(current, chosen, map[string]bool{"rosetta": true})
	want := [][]string{{"config", "set", "default_distro", "ubuntu"}, {"config", "set", "default_cpus", "4"}, {"config", "set", "share_users", "true"}}
	if !slices.EqualFunc(settings, want, slices.Equal) {
		t.Fatalf("settings = %v", settings)
	}
	wantAfter := [][]string{{"dns", "enable"}, {"docker", "enable"}, {"vm", "create", "ubuntu"}}
	if !slices.EqualFunc(after, wantAfter, slices.Equal) {
		t.Fatalf("after = %v", after)
	}
	settings, after = setupSteps(current, current, nil)
	if len(settings) != 0 || len(after) != 1 || after[0][0] != "vm" {
		t.Fatalf("defaults must only create the VM: %v %v", settings, after)
	}
}

// stubSetup replaces the wizard and admin runner and records every admin call.
func stubSetup(t *testing.T, result tui.SetupResult) *[][]string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("MACH_HOME", root)
	t.Setenv("MACH_NO_ONBOARDING", "")
	t.Setenv("CI", "")
	calls := new([][]string)
	oldWizard, oldAdmin, oldStdin, oldLoad := runSetupWizard, setupAdmin, stdinIsTerminal, loadSetupDefaults
	t.Cleanup(func() {
		runSetupWizard, setupAdmin, stdinIsTerminal, loadSetupDefaults = oldWizard, oldAdmin, oldStdin, oldLoad
	})
	loadSetupDefaults = func(context.Context, string) tui.SetupChoices { return builtinSetupDefaults() }
	runSetupWizard = func(context.Context, tui.SetupOptions, io.Reader, io.Writer) (tui.SetupResult, error) {
		return result, nil
	}
	setupAdmin = func(_ context.Context, args []string, _, _ io.Writer) int {
		*calls = append(*calls, args)
		return 0
	}
	return calls
}

func TestSetupFlowCancelWritesNothing(t *testing.T) {
	calls := stubSetup(t, tui.SetupResult{})
	root, _ := stateRoot()
	var out, errOut bytes.Buffer
	if code := runSetupFlow(t.Context(), root, false, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if len(*calls) != 0 {
		t.Fatalf("cancel ran %v", *calls)
	}
	if _, err := os.Stat(setupMarkerPath(root)); !os.IsNotExist(err) {
		t.Fatal("explicit cancel must not write the marker")
	}
	// The automatic first-run offer remembers the refusal once.
	if code := runSetupFlow(t.Context(), root, true, nil, &out, &errOut); code != 0 || setupNeeded(root, noEnv) {
		t.Fatalf("automatic skip must record a marker (exit %d)", code)
	}
}

func TestSetupFlowAcceptApplies(t *testing.T) {
	choices := builtinSetupDefaults()
	choices.Distro, choices.Docker = "ubuntu", true
	calls := stubSetup(t, tui.SetupResult{Accepted: true, Choices: choices})
	root, _ := stateRoot()
	var out, errOut bytes.Buffer
	if code := runSetupFlow(t.Context(), root, true, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	want := [][]string{{"config", "set", "default_distro", "ubuntu"}, {"docker", "enable"}, {"vm", "create", "ubuntu"}}
	if !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Fatalf("calls = %v", *calls)
	}
	data, err := os.ReadFile(setupMarkerPath(root))
	if err != nil || strings.TrimSpace(string(data)) != setupMarkerDone {
		t.Fatalf("marker = %q, %v", data, err)
	}
	if !strings.Contains(out.String(), "Ubuntu") {
		t.Fatalf("summary missing: %q", out.String())
	}
}

func TestFirstRunGateNeverPromptsWithoutTerminal(t *testing.T) {
	calls := stubSetup(t, tui.SetupResult{Accepted: true, Choices: builtinSetupDefaults()})
	wizard := 0
	runSetupWizard = func(context.Context, tui.SetupOptions, io.Reader, io.Writer) (tui.SetupResult, error) {
		wizard++
		return tui.SetupResult{}, nil
	}
	var out, errOut bytes.Buffer // not a *os.File: stdout is not a terminal
	for _, stdin := range []bool{false, true} {
		stdinIsTerminal = func() bool { return stdin }
		if code := firstRunGate(t.Context(), []string{"vm", "ls"}, &out, &errOut); code != -1 {
			t.Fatalf("gate stopped a non-interactive command: %d", code)
		}
	}
	if wizard != 0 || len(*calls) != 0 {
		t.Fatalf("wizard ran without a terminal: %d %v", wizard, *calls)
	}
}

func TestSetupExempt(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"version"}, {"completion", "zsh"}, {"__complete", "vm"}, {"onboarding"}, {"skill", "install", "claude"}, {"vm", "ls", "--json"}, {"vm", "--help"}, {"system", "install"}} {
		if !setupExempt(args) {
			t.Errorf("%v must not trigger setup", args)
		}
	}
	for _, args := range [][]string{{}, {"vm", "ls"}, {"docker", "enable"}} {
		if setupExempt(args) {
			t.Errorf("%v must be eligible", args)
		}
	}
}

func TestSetupRequiresTerminal(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runSetup(t.Context(), nil, &out, &errOut); code != exitUsage || !strings.Contains(errOut.String(), "terminal") {
		t.Fatalf("exit=%d stderr=%q", code, errOut.String())
	}
}

func TestOnboardingRunsInteractivelyFromDashboard(t *testing.T) {
	if !interactiveMachctl([]string{"onboarding"}) {
		t.Fatal(":onboarding must take over the terminal")
	}
	for _, args := range [][]string{{"vm", "ls"}, {"onboarding", "extra"}, {}} {
		if interactiveMachctl(args) {
			t.Fatalf("%v must stream into a pane", args)
		}
	}
}
