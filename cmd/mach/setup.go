package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/control"
	"github.com/m0tay/mach/internal/distro"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
)

// First-run state lives in a marker file in the state root, not in config.yaml.
// A marker needs no controller (the gate runs before one is reachable), is not
// subject to the controller's "no running VMs" rule for config writes, and
// cannot be clobbered by a nix-darwin settings activation.
const (
	setupMarkerFile    = "setup"
	setupManagedFile   = "nix-managed-settings"
	setupMarkerDone    = "completed"
	setupMarkerSkipped = "skipped"
)

// Seams for tests.
var (
	runSetupWizard    = tui.RunSetup
	loadSetupDefaults = currentSetupDefaults
	setupAdmin        func(context.Context, []string, io.Writer, io.Writer) int
	// inSetup stops the setup flow's own admin calls from re-triggering setup.
	inSetup bool
)

func init() { setupAdmin = runAdmin }

func setupMarkerPath(root string) string { return filepath.Join(root, setupMarkerFile) }

// markSetup records that setup ran ("completed") or was declined ("skipped").
func markSetup(root, state string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	return writeFileAtomic(setupMarkerPath(root), []byte(state+"\n"), 0o600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".setup-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// setupNeeded reports whether first-run setup should be offered on this state
// root. It never talks to the controller. A root that already holds a user VM
// belongs to someone who has been using Mach, so it is treated as set up.
func setupNeeded(root string, lookup func(string) string) bool {
	if lookup("MACH_NO_SETUP") != "" && lookup("MACH_NO_SETUP") != "0" || lookup("CI") != "" {
		return false
	}
	if _, err := os.Stat(setupMarkerPath(root)); err == nil {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(root, "machines"))
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "mach-") {
			return false
		}
	}
	return true
}

// managedSettings lists the config keys nix-darwin applies (programs.mach.settings).
// The module writes them, one per line, to <state root>/nix-managed-settings.
// A key listed there wins: the wizard does not ask about it and never writes it.
func managedSettings(root string) map[string]bool {
	data, err := os.ReadFile(filepath.Join(root, setupManagedFile))
	if err != nil {
		return nil
	}
	managed := map[string]bool{}
	for _, line := range strings.Fields(string(data)) {
		managed[line] = true
	}
	return managed
}

func builtinSetupDefaults() tui.SetupChoices {
	return tui.SetupChoices{Distro: distro.Default, CPUs: 2, MemoryMiB: 2048, DiskGiB: 20, Rosetta: true, CreateVM: true}
}

// currentSetupDefaults reads the live settings so the wizard preselects what
// is already configured. An unreachable controller leaves the built-in defaults.
func currentSetupDefaults(ctx context.Context, root string) tui.SetupChoices {
	defaults := builtinSetupDefaults()
	conn, err := control.Connect(root)
	if err != nil {
		return defaults
	}
	defer conn.Close()
	// A controller that is not up must not stall the wizard; fall back.
	request, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	response, err := api.NewSystemServiceClient(conn).GetConfig(request, &api.GetConfigRequest{})
	if err != nil {
		return defaults
	}
	for _, entry := range response.GetEntries() {
		value := entry.GetValue()
		number, _ := strconv.ParseUint(value, 10, 64)
		switch entry.GetKey() {
		case tui.SetupDistro:
			defaults.Distro = value
		case tui.SetupCPUs:
			defaults.CPUs = uint32(number)
		case tui.SetupMemory:
			defaults.MemoryMiB = number
		case tui.SetupDisk:
			defaults.DiskGiB = number
		case tui.SetupShare:
			defaults.ShareUsers = value == "true"
		case tui.SetupRosetta:
			defaults.Rosetta = value == "true"
		case tui.SetupDNS:
			defaults.DNS = value == "true"
		}
	}
	// Do not suggest a second default VM to someone who already has one.
	machine, err := api.NewMachineServiceClient(conn).GetMachine(request, &api.GetMachineRequest{})
	if err == nil && machine.GetMachine().GetName() != "" {
		defaults.CreateVM = false
	}
	return defaults
}

// setupSteps turns choices into the admin commands that apply them, skipping
// settings that are managed elsewhere or already hold the chosen value.
func setupSteps(current, chosen tui.SetupChoices, managed map[string]bool) (settings, after [][]string) {
	set := func(key, value string, changed bool) {
		if changed && !managed[key] {
			settings = append(settings, []string{"config", "set", key, value})
		}
	}
	set(tui.SetupDistro, chosen.Distro, chosen.Distro != current.Distro)
	set(tui.SetupCPUs, strconv.FormatUint(uint64(chosen.CPUs), 10), chosen.CPUs != current.CPUs)
	set(tui.SetupMemory, strconv.FormatUint(chosen.MemoryMiB, 10), chosen.MemoryMiB != current.MemoryMiB)
	set(tui.SetupDisk, strconv.FormatUint(chosen.DiskGiB, 10), chosen.DiskGiB != current.DiskGiB)
	set(tui.SetupShare, strconv.FormatBool(chosen.ShareUsers), chosen.ShareUsers != current.ShareUsers)
	set(tui.SetupRosetta, strconv.FormatBool(chosen.Rosetta), chosen.Rosetta != current.Rosetta)
	if chosen.DNS != current.DNS {
		verb := map[bool]string{true: "enable", false: "disable"}[chosen.DNS]
		after = append(after, []string{"dns", verb})
	}
	if chosen.Docker {
		after = append(after, []string{"docker", "enable"})
	}
	if chosen.Builder {
		after = append(after, []string{"builder", "enable"})
	}
	if chosen.CreateVM {
		after = append(after, []string{"vm", "create", chosen.Distro})
	}
	return settings, after
}

// applySetup writes the chosen settings, records completion, then runs the
// remaining steps through the same admin paths a user would type. It returns
// the first nonzero exit code.
func applySetup(ctx context.Context, root string, current, chosen tui.SetupChoices, managed map[string]bool, stdout, stderr io.Writer) int {
	inSetup = true
	defer func() { inSetup = false }()
	fmt.Fprintln(stdout, "Applying:")
	for _, line := range tui.SetupSummaryLines(chosen, managed) {
		fmt.Fprintln(stdout, "  "+line)
	}
	settings, after := setupSteps(current, chosen, managed)
	for _, args := range settings {
		var quiet bytes.Buffer
		if code := setupAdmin(ctx, args, &quiet, stderr); code != 0 {
			printError(stderr, "setup stopped: "+strings.Join(append([]string{"machctl"}, args...), " ")+" failed; nothing recorded")
			return code
		}
	}
	if err := markSetup(root, setupMarkerDone); err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	for _, args := range after {
		if code := setupAdmin(ctx, args, stdout, stderr); code != 0 {
			printError(stderr, "setup step failed: machctl "+strings.Join(args, " ")+"; setup is recorded, rerun that command when ready")
			return code
		}
	}
	fmt.Fprintln(stdout, "Setup complete. Change any of this later with 'machctl config set' or 'machctl setup'.")
	return 0
}

// runSetupFlow runs the wizard and applies it. When automatic is set (first-run
// offer) cancelling records "skipped" so the offer is not repeated; an explicit
// `machctl setup` that is cancelled writes nothing.
func runSetupFlow(ctx context.Context, root string, automatic bool, in *os.File, stdout io.Writer, stderr io.Writer) int {
	managed := managedSettings(root)
	current := loadSetupDefaults(ctx, root)
	result, err := runSetupWizard(ctx, tui.SetupOptions{
		Defaults: current, Managed: managed, Theme: tui.NewTheme(tui.DetectCapabilities()),
	}, in, stdout)
	if err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	if !result.Accepted {
		if automatic {
			_ = markSetup(root, setupMarkerSkipped)
			fmt.Fprintln(stdout, "Setup skipped. Run 'machctl setup' any time.")
		} else {
			fmt.Fprintln(stdout, "Setup cancelled; nothing was changed.")
		}
		return 0
	}
	return applySetup(ctx, root, current, result.Choices, managed, stdout, stderr)
}

// runSetup implements `machctl setup`.
func runSetup(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		printError(stderr, "Usage: machctl setup")
		return exitUsage
	}
	if !stdinIsTerminal() || !tuiStdoutIsTerminal(stdout) {
		printError(stderr, "machctl setup needs a terminal; use 'machctl config set KEY VALUE' in scripts")
		return exitUsage
	}
	root, err := stateRoot()
	if err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	return runSetupFlow(ctx, root, false, os.Stdin, stdout, stderr)
}

// setupExempt lists machctl invocations that never trigger the first-run offer.
func setupExempt(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if slices.Contains([]string{"help", "version", "completion", "__complete", "skill", "setup", "--help", "-h", "--version"}, args[0]) || slices.Contains(args, "--json") || slices.Contains(args, "--help") {
		return true
	}
	// Launchd management and host-side container setup happen before a
	// controller exists, so they are not the moment to ask about defaults.
	return len(args) >= 2 && (args[0] == "system" && slices.Contains([]string{"start", "stop", "restart", "install", "uninstall"}, args[1]) || args[0] == "container" && (args[1] == "setup" || args[1] == "dns"))
}

// firstRunGate offers setup on a state root that has not completed it. It
// returns -1 to carry on with the command, or an exit code to stop with. It
// never prompts without a terminal on both stdin and stdout.
func firstRunGate(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if inSetup || setupExempt(args) || !stdinIsTerminal() || !tuiStdoutIsTerminal(stdout) {
		return -1
	}
	root, err := stateRoot()
	if err != nil || !setupNeeded(root, os.Getenv) {
		return -1
	}
	if code := runSetupFlow(ctx, root, true, os.Stdin, stdout, stderr); code != 0 {
		return code
	}
	return -1
}

// portalFirstRun is the same offer for a bare `mach` entering a guest.
func portalFirstRun(ctx context.Context, stdin, stdout *os.File, stderr io.Writer) int {
	if inSetup {
		return -1
	}
	root, err := stateRoot()
	if err != nil || !setupNeeded(root, os.Getenv) {
		return -1
	}
	if code := runSetupFlow(ctx, root, true, stdin, stdout, stderr); code != 0 {
		return code
	}
	return -1
}
