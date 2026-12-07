//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/tests/e2e/harness"
)

type e2Machine struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Distro   string `json:"distro"`
	CPUs     uint32 `json:"cpus"`
	Memory   uint64 `json:"memory_mib,string"` // protojson writes 64-bit integers as strings
	Disk     uint64 `json:"disk_gib,string"`
	Isolated bool   `json:"isolated"`
	State    string `json:"state"`
}

func e2MustContain(t *testing.T, result harness.Result, text string) {
	t.Helper()
	if !strings.Contains(result.Stdout+result.Stderr, text) {
		t.Fatalf("expected %q in output, got stdout=%q stderr=%q", text, result.Stdout, result.Stderr)
	}
}

func e2MustCode(t *testing.T, result harness.Result, code int) {
	t.Helper()
	if result.Code != code {
		t.Fatalf("expected exit %d, got %d\nstdout:\n%s\nstderr:\n%s", code, result.Code, result.Stdout, result.Stderr)
	}
}

func e2MustJSONMachines(t *testing.T, result harness.Result) []e2Machine {
	t.Helper()
	e2MustCode(t, result, 0)
	var response struct {
		Machines []e2Machine `json:"machines"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &response); err != nil {
		t.Fatalf("decode vm ls --json: %v\n%s", err, result.Stdout)
	}
	return response.Machines
}

func e2MustJSONMachine(t *testing.T, result harness.Result) e2Machine {
	t.Helper()
	e2MustCode(t, result, 0)
	var response struct {
		Machine e2Machine `json:"machine"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &response); err != nil {
		t.Fatalf("decode vm inspect --json: %v\n%s", err, result.Stdout)
	}
	if response.Machine.Name == "" {
		t.Fatalf("vm inspect --json returned no machine: %s", result.Stdout)
	}
	return response.Machine
}

func e2Names(machines []e2Machine) []string {
	names := make([]string, 0, len(machines))
	for _, machine := range machines {
		names = append(names, machine.Name)
	}
	return names
}

func e2RawImage(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.raw")
	data := make([]byte, 512)
	for index := range data {
		data[index] = byte(index)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func e2CleanupVM(t *testing.T, e *harness.Env, name string) {
	t.Helper()
	t.Cleanup(func() {
		_ = e.Machctl("vm", "stop", name)
		result := e.Machctl("vm", "rm", name, "--force")
		if result.Code != 0 && !strings.Contains(result.Stdout+result.Stderr, "machine not found") {
			t.Errorf("cleanup vm %s: exit %d: %s%s", name, result.Code, result.Stdout, result.Stderr)
		}
	})
}

// e2RunContext is used only for vm logs --follow, whose intentional stream
// lifetime must be bounded by a context rather than by a process timeout.
func e2RunContext(ctx context.Context, e *harness.Env, args ...string) harness.Result {
	started := time.Now()
	command := e.Command(ctx, "machctl", args...)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	code := 0
	if err != nil {
		code = 1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
	}
	return harness.Result{Stdout: stdout.String(), Stderr: stderr.String(), Code: code, Duration: time.Since(started)}
}

func TestE2VMCreateListInspect(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm create", "vm ls", "vm inspect", "vm rm", "vm default")

	result := e.Machctl("vm", "create", "debian")
	e2MustCode(t, result, 0)
	e2MustContain(t, result, "debian: stopped")
	e2CleanupVM(t, e, "debian")

	raw := e2RawImage(t)
	name := e.Name("create-flags")
	result = e.Machctl("vm", "create", "debian", "--name", name, "--cpus", "2", "--memory", "1536", "--disk", "1", "--image", raw, "--isolated")
	e2MustCode(t, result, 0)
	e2MustContain(t, result, name+": stopped")
	e2CleanupVM(t, e, name)

	bad := e.Machctl("vm", "create", "debian", "--name", "Bad_Name")
	e2MustCode(t, bad, 2)
	e2MustContain(t, bad, "machine name must contain only lowercase letters")
	badList := e.Machctl("vm", "ls", "--unknown")
	e2MustCode(t, badList, 2)
	e2MustContain(t, badList, "expected [--system]")

	for _, args := range [][]string{{"vm", "ls"}, {"vm", "ls", "--system"}, {"vm", "ls", "--json"}, {"vm", "ls", "--system", "--json"}} {
		listed := e.Machctl(args...)
		if strings.Contains(args[len(args)-1], "json") {
			machines := e2MustJSONMachines(t, listed)
			if len(machines) < 2 {
				t.Fatalf("%v listed %d machines, want auto and explicit VMs", args, len(machines))
			}
		} else {
			e2MustCode(t, listed, 0)
			e2MustContain(t, listed, "NAME")
		}
	}

	inspect := e.Machctl("vm", "inspect", name)
	e2MustCode(t, inspect, 0)
	e2MustContain(t, inspect, "name:")
	missingInspect := e.Machctl("vm", "inspect", e.Name("missing-inspect"))
	e2MustCode(t, missingInspect, 3)
	e2MustContain(t, missingInspect, "not found")
	metadata := e2MustJSONMachine(t, e.Machctl("vm", "inspect", name, "--json"))
	if metadata.Name != name || metadata.Distro != "debian" || metadata.CPUs != 2 || metadata.Memory != 1536 || metadata.Disk != 1 || !metadata.Isolated || metadata.State != "stopped" {
		t.Fatalf("unexpected created metadata: %+v", metadata)
	}

	defaultVM := e.Machctl("vm", "default")
	e2MustCode(t, defaultVM, 0)
	e2MustContain(t, defaultVM, "debian")
	setDefault := e.Machctl("vm", "default", name)
	e2MustCode(t, setDefault, 0)
	e2MustContain(t, setDefault, "default: "+name)
}

func TestE2VMLifecycleCloneRenameDefault(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm start", "vm stop", "vm restart", "vm rm", "vm clone", "vm rename", "vm default", "vm inspect")

	source := e.VM("debian")
	for _, verb := range []string{"start", "stop", "restart"} {
		result := e.Machctl("vm", verb, source, "--force")
		e2MustCode(t, result, 2)
		e2MustContain(t, result, "run 'machctl help vm'")
	}
	for _, verb := range []string{"start", "stop", "restart"} {
		result := e.Machctl("vm", verb, e.Name("missing-"+verb))
		e2MustCode(t, result, 3)
		e2MustContain(t, result, "not found")
	}

	stopped := e.Machctl("vm", "stop", source)
	e2MustCode(t, stopped, 0)
	e2MustContain(t, stopped, "stopped")
	secondStop := e.Machctl("vm", "stop", source)
	e2MustCode(t, secondStop, 3)
	e2MustContain(t, secondStop, "no controller-owned worker")
	started := e.Machctl("vm", "start", source)
	e2MustCode(t, started, 0)
	// restart returns once the new worker is launched ("starting"); wait for
	// the guest itself rather than expecting "running" in the reply.
	restarted := e.Machctl("vm", "restart", source)
	e2MustCode(t, restarted, 0)
	e2MustContain(t, restarted, source+": ")
	e2WaitGuest(t, e, source)
	e2MustCode(t, e.Machctl("vm", "stop", source), 0)

	clone := e.Name("clone")
	cloned := e.Machctl("vm", "clone", source, clone)
	e2MustCode(t, cloned, 0)
	e2MustContain(t, cloned, clone+": stopped")
	e2CleanupVM(t, e, clone)

	if result := e.Machctl("vm", "start", source); result.Code != 0 {
		t.Fatalf("restart source for clone failure: %+v", result)
	}
	cloneRunning := e.Machctl("vm", "clone", source, e.Name("clone-running"))
	e2MustCode(t, cloneRunning, 4)
	e2MustContain(t, cloneRunning, "stop the controller-owned worker")
	e2MustCode(t, e.Machctl("vm", "stop", source), 0)

	renamed := e.Name("renamed")
	rename := e.Machctl("vm", "rename", clone, renamed)
	e2MustCode(t, rename, 0)
	e2MustContain(t, rename, renamed+": stopped")
	// The clone cleanup is now responsible for the new name.
	e2CleanupVM(t, e, renamed)
	if result := e.Machctl("vm", "inspect", clone); result.Code != 3 {
		t.Fatalf("old clone name remained after rename: %+v", result)
	}

	e2MustCode(t, e.Machctl("vm", "start", renamed), 0)
	renameRunning := e.Machctl("vm", "rename", renamed, e.Name("rename-running"))
	e2MustCode(t, renameRunning, 4)
	e2MustContain(t, renameRunning, "stop the machine before renaming it")

	rmRunning := e.Machctl("vm", "rm", renamed)
	e2MustCode(t, rmRunning, 4)
	e2MustContain(t, rmRunning, "stop the controller-owned worker")
	rmForcedRunning := e.Machctl("vm", "rm", renamed, "--force")
	e2MustCode(t, rmForcedRunning, 4)
	e2MustContain(t, rmForcedRunning, "stop the controller-owned worker")
	e2MustCode(t, e.Machctl("vm", "stop", renamed), 0)

	e2MustCode(t, e.Machctl("vm", "default", renamed), 0)
	removed := e.Machctl("vm", "rm", renamed, "--force")
	e2MustCode(t, removed, 0)
	e2MustContain(t, removed, "deleted")
	missingRemove := e.Machctl("vm", "rm", e.Name("missing-remove"))
	e2MustCode(t, missingRemove, 3)
	e2MustContain(t, missingRemove, "machine not found")
	cleared := e.Machctl("vm", "default")
	e2MustCode(t, cleared, 3)
	e2MustContain(t, cleared, "no default machine configured")
}

func TestE2VMLogsAndTransfer(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm logs", "vm upload", "vm download")

	name := e.VM("debian")
	// A healthy worker writes structured logs elsewhere; its worker log
	// file exists but may be empty, so only the exit code is meaningful.
	e2MustCode(t, e.Machctl("vm", "logs", name), 0)
	// The guest mirrors its journal to the console shortly after boot.
	e2EventuallyLog(t, e, name, "--console")
	missingLogs := e.Machctl("vm", "logs", e.Name("missing-logs"))
	e2MustCode(t, missingLogs, 3)
	e2MustContain(t, missingLogs, "not found")

	e2MustCode(t, e.Machctl("vm", "restart", name), 0)
	e2WaitGuest(t, e, name) // the console rotates when the new worker opens it
	e2EventuallyLog(t, e, name, "--console", "--previous")
	followContext, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	follow := e2RunContext(followContext, e, "vm", "logs", name, "--console", "--follow")
	cancel()
	if follow.Duration > 5*time.Second || strings.TrimSpace(follow.Stdout) == "" {
		t.Fatalf("bounded vm logs --follow failed: duration=%s code=%d stdout=%q stderr=%q", follow.Duration, follow.Code, follow.Stdout, follow.Stderr)
	}

	payload := make([]byte, 128<<10)
	for index := range payload {
		payload[index] = byte(index*31 + 7)
	}
	guestPath := "/tmp/" + e.Name("transfer.bin")
	upload := e.Stdin(bytes.NewReader(payload)).Machctl("vm", "upload", name, guestPath)
	e2MustCode(t, upload, 0)
	download := e.Machctl("vm", "download", name, guestPath)
	e2MustCode(t, download, 0)
	if got, want := sha256.Sum256([]byte(download.Stdout)), sha256.Sum256(payload); got != want {
		t.Fatalf("transfer checksum mismatch: got %x want %x", got, want)
	}

	missing := e.Machctl("vm", "download", e.Name("missing"), guestPath)
	e2MustCode(t, missing, 3)
	e2MustContain(t, missing, "machine")
	missingUpload := e.Stdin(bytes.NewReader(payload)).Machctl("vm", "upload", e.Name("missing-upload"), guestPath)
	e2MustCode(t, missingUpload, 3)
	e2MustContain(t, missingUpload, "machine")
}

func TestE2VMRunRm(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm run", "vm ls")

	before := e2Names(e2MustJSONMachines(t, e.Machctl("vm", "ls", "--json")))
	runToken := e.Name("run-token")
	success := e.Machctl("vm", "run", "--rm", "debian", "--", "sh", "-c", "printf '%s\\n' \"$1\"", "mach-run", runToken)
	e2MustCode(t, success, 0)
	e2MustContain(t, success, runToken)
	afterSuccess := e2Names(e2MustJSONMachines(t, e.Machctl("vm", "ls", "--json")))
	if fmt.Sprint(afterSuccess) != fmt.Sprint(before) {
		t.Fatalf("vm run --rm left a machine after success: before=%v after=%v", before, afterSuccess)
	}

	failure := e.Machctl("vm", "run", "--rm", "debian", "--", "sh", "-c", "exit 7")
	e2MustCode(t, failure, 7)
	afterFailure := e2Names(e2MustJSONMachines(t, e.Machctl("vm", "ls", "--json")))
	if fmt.Sprint(afterFailure) != fmt.Sprint(before) {
		t.Fatalf("vm run --rm left a machine after failure: before=%v after=%v", before, afterFailure)
	}

	usage := e.Machctl("vm", "run", "debian", "--", "true")
	e2MustCode(t, usage, 2)
	e2MustContain(t, usage, "Usage: machctl vm run --rm DISTRO -- COMMAND")
}

func TestE2VMExportImport(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm export", "vm import", "vm inspect", "vm rm")

	source := e.VM("debian")
	e2MustCode(t, e.Machctl("vm", "stop", source), 0)
	original := e2MustJSONMachine(t, e.Machctl("vm", "inspect", source, "--json"))
	exportDir := t.TempDir()
	exportPath := filepath.Join(exportDir, e.Name("disk.raw"))
	exported := e.Machctl("vm", "export", source, exportPath)
	e2MustCode(t, exported, 0)
	e2MustContain(t, exported, "exported")
	if _, err := os.Stat(exportPath + ".mach-meta"); err != nil {
		t.Fatalf("export metadata missing: %v", err)
	}

	duplicateExport := e.Machctl("vm", "export", source, exportPath)
	e2MustCode(t, duplicateExport, 4)
	e2MustContain(t, duplicateExport, "already exists")
	missingExport := e.Machctl("vm", "export", e.Name("missing-export"), filepath.Join(exportDir, "missing-export.raw"))
	e2MustCode(t, missingExport, 3)
	e2MustContain(t, missingExport, "machine not found")

	importedName := e.Name("imported")
	imported := e.Machctl("vm", "import", exportPath, importedName)
	e2MustCode(t, imported, 0)
	e2MustContain(t, imported, importedName+": imported")
	e2CleanupVM(t, e, importedName)
	importedMetadata := e2MustJSONMachine(t, e.Machctl("vm", "inspect", importedName, "--json"))
	if importedMetadata.Name != importedName || importedMetadata.Distro != original.Distro || importedMetadata.CPUs != original.CPUs || importedMetadata.Memory != original.Memory || importedMetadata.Disk != original.Disk || importedMetadata.Isolated != original.Isolated {
		t.Fatalf("export/import did not preserve machine metadata: original=%+v imported=%+v", original, importedMetadata)
	}
	if importedMetadata.ID == original.ID {
		t.Fatalf("import reused source machine identity %q", original.ID)
	}

	duplicateImport := e.Machctl("vm", "import", exportPath, importedName)
	e2MustCode(t, duplicateImport, 4)
	e2MustContain(t, duplicateImport, "machine already exists")
	missingImport := e.Machctl("vm", "import", filepath.Join(exportDir, "missing.raw"), e.Name("missing-import"))
	e2MustCode(t, missingImport, 2)
	e2MustContain(t, missingImport, "import source")
}

func TestE2VMListDuringCreate(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("vm create", "vm ls", "vm rm")

	raw := filepath.Join(t.TempDir(), "large.raw")
	file, err := os.Create(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(32 << 20); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	name := e.Name("listing-create")
	createDone := make(chan harness.Result, 1)
	listDone := make(chan harness.Result, 1)
	go func() {
		createDone <- e.Machctl("vm", "create", "debian", "--name", name, "--image", raw, "--disk", "1", "--isolated")
	}()
	go func() { listDone <- e.Machctl("vm", "ls") }()

	var listed, created harness.Result
	select {
	case listed = <-listDone:
	case <-time.After(30 * time.Second):
		t.Fatal("vm ls did not return within the failure guard")
	}
	select {
	case created = <-createDone:
	case <-time.After(30 * time.Second):
		t.Fatal("vm create did not return within the failure guard")
	}
	e2MustCode(t, listed, 0)
	if listed.Duration >= time.Second {
		t.Fatalf("vm ls took %s during create", listed.Duration)
	}
	e2MustCode(t, created, 0)
	e2CleanupVM(t, e, name)
}

func e2WaitGuest(t *testing.T, e *harness.Env, name string) {
	t.Helper()
	e.Eventually(5*time.Minute, func() error {
		if result := e.Mach("-m", name, "true"); result.Code != 0 {
			return fmt.Errorf("guest %s not ready (exit %d): %s", name, result.Code, strings.TrimSpace(result.Stderr))
		}
		return nil
	})
}

func e2EventuallyLog(t *testing.T, e *harness.Env, name string, flags ...string) {
	t.Helper()
	e.Eventually(2*time.Minute, func() error {
		result := e.Machctl(append([]string{"vm", "logs", name}, flags...)...)
		if result.Code != 0 || strings.TrimSpace(result.Stdout) == "" {
			return fmt.Errorf("vm logs %v: exit %d, %d bytes, %s", flags, result.Code, len(result.Stdout), strings.TrimSpace(result.Stderr))
		}
		return nil
	})
}
