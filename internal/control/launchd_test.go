package control

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLaunchAgentPlist(t *testing.T) {
	data, err := launchAgentPlist("/Users/test/Mach & tools/.mach-real", "/Users/test/scratch & state")
	if err != nil {
		t.Fatal(err)
	}
	var document struct{ XMLName xml.Name }
	if err := xml.Unmarshal(data, &document); err != nil || document.XMLName.Local != "plist" {
		t.Fatalf("invalid launchd plist: %v", err)
	}
	for _, expected := range []string{
		"<key>Label</key><string>" + launchdLabel + "</string>",
		"<key>Program</key><string>/Users/test/Mach &amp; tools/.mach-real</string>",
		"<key>ProgramArguments</key><array><string>machd</string></array>",
		"<key>MACH_HOME</key><string>/Users/test/scratch &amp; state</string>",
		"<key>StandardErrorPath</key><string>/Users/test/scratch &amp; state/logs/machd.stderr.log</string>",
		"<key>StandardOutPath</key><string>/Users/test/scratch &amp; state/logs/machd.stderr.log</string>",
		"<key>SockPathName</key><string>/Users/test/scratch &amp; state/run/machd.sock</string>",
		"<key>SockPathMode</key><integer>384</integer>",
	} {
		if !strings.Contains(string(data), expected) {
			t.Errorf("plist missing %q", expected)
		}
	}
}

func TestMenuLaunchAgentPlist(t *testing.T) {
	data, err := menuLaunchAgentPlist("/Users/test/Mach & tools/.mach-real", "/Users/test/scratch & state")
	if err != nil {
		t.Fatal(err)
	}
	var document struct{ XMLName xml.Name }
	if err := xml.Unmarshal(data, &document); err != nil || document.XMLName.Local != "plist" {
		t.Fatalf("invalid launchd plist: %v", err)
	}
	for _, expected := range []string{
		"<key>Label</key><string>" + menuLaunchdLabel + "</string>",
		"<key>Program</key><string>/Users/test/Mach &amp; tools/.mach-real</string>",
		"<key>ProgramArguments</key><array><string>machd</string><string>menu-worker</string></array>",
		"<key>MACH_HOME</key><string>/Users/test/scratch &amp; state</string>",
		"<key>ProcessType</key><string>Interactive</string>",
		"<key>RunAtLoad</key><true/>",
		"<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>",
	} {
		if !strings.Contains(string(data), expected) {
			t.Errorf("plist missing %q", expected)
		}
	}
	if _, ok := ownedLaunchAgentProgramFor(data, "/Users/test/scratch & state", menuLaunchAgentPlist); !ok {
		t.Fatal("menu launch agent was not recognized as owned")
	}
	if _, ok := ownedLaunchAgentProgram(data, "/Users/test/scratch & state"); ok {
		t.Fatal("menu launch agent matched the controller shape")
	}
}

func TestChangeLaunchAgentsOrdersJobsSafely(t *testing.T) {
	previous := changeLaunchAgentJob
	t.Cleanup(func() { changeLaunchAgentJob = previous })

	tests := []struct {
		action string
		want   string
	}{
		{"install", "controller:install,menu:install"},
		{"start", "controller:start,menu:start"},
		{"stop", "menu:stop,controller:stop"},
		{"restart", "menu:stop,controller:restart,menu:start"},
		{"uninstall", "menu:uninstall,controller:uninstall"},
	}
	for _, test := range tests {
		t.Run(test.action, func(t *testing.T) {
			var calls []string
			changeLaunchAgentJob = func(_ context.Context, _ string, action string, spec launchAgentSpec) error {
				calls = append(calls, spec.role+":"+action)
				return nil
			}
			if err := ChangeLaunchAgents(context.Background(), "/tmp/mach-home", test.action); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(calls, ","); got != test.want {
				t.Fatalf("launch agent calls = %q, want %q", got, test.want)
			}
		})
	}

	changeLaunchAgentJob = func(_ context.Context, _ string, action string, spec launchAgentSpec) error {
		if spec.label == menuLaunchdLabel && action == "stop" {
			return fmt.Errorf("menu is absent: %w", os.ErrNotExist)
		}
		return nil
	}
	if err := ChangeLaunchAgents(context.Background(), "/tmp/mach-home", "stop"); err != nil {
		t.Fatalf("stop rejected an installation without the new menu job: %v", err)
	}
}

func TestCanonicalMachdExecutable(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, ".mach-real")
	if err := os.WriteFile(real, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mach-agent"), []byte("agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mach", "machctl", "machd"} {
		if err := os.Symlink(".mach-real", filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := canonicalMachdExecutable(filepath.Join(dir, "machctl"))
	if err != nil {
		t.Fatal(err)
	}
	resolvedReal, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(resolvedReal), "machd"); got != want {
		t.Fatalf("canonical executable = %q, want %q", got, want)
	}
	if err := os.Remove(filepath.Join(dir, "mach-agent")); err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalMachdExecutable(filepath.Join(dir, "mach")); err == nil {
		t.Fatal("canonicalMachdExecutable accepted an installation without mach-agent")
	}
	externalAgent := filepath.Join(t.TempDir(), "mach-agent")
	if err := os.WriteFile(externalAgent, []byte("agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalAgent, filepath.Join(dir, "mach-agent")); err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalMachdExecutable(filepath.Join(dir, "mach")); err == nil {
		t.Fatal("canonicalMachdExecutable accepted a symlinked mach-agent")
	}
}

func TestLaunchAgentProgramAcceptsOnlyExactOwnedShape(t *testing.T) {
	data, err := launchAgentPlist("/old/bin/machd", "/tmp/mach-home")
	if err != nil {
		t.Fatal(err)
	}
	program, err := launchAgentProgram(data)
	if err != nil {
		t.Fatal(err)
	}
	if program != "/old/bin/machd" {
		t.Fatalf("Program = %q", program)
	}
	if got, ok := ownedLaunchAgentProgram(data, "/tmp/mach-home"); !ok || got != program {
		t.Fatal("owned launch agent was not recognized")
	}
	foreign := strings.Replace(string(data), "</dict></plist>", "<key>KeepAlive</key><true/></dict></plist>", 1)
	if _, ok := ownedLaunchAgentProgram([]byte(foreign), "/tmp/mach-home"); ok {
		t.Fatal("foreign launch agent matched the owned shape")
	}
	if _, ok := ownedLaunchAgentProgram(data, "/tmp/other-home"); ok {
		t.Fatal("launch agent with another state directory matched the owned shape")
	}
	arbitrary, err := launchAgentPlist("/tmp/evil", "/tmp/mach-home")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ownedLaunchAgentProgram(arbitrary, "/tmp/mach-home"); ok {
		t.Fatal("launch agent with an arbitrary Program matched the owned shape")
	}
}

func TestLaunchAgentUpgradeSequence(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || os.Geteuid() == 0 {
		t.Skip("launchd management is available only to a non-root Apple Silicon macOS user")
	}
	root, plistPath, oldPlist, newPlist := prepareLaunchAgentUpgrade(t)
	var calls []string
	launchctlCommand = func(_ context.Context, args ...string) error {
		calls = append(calls, args[0])
		return nil
	}
	if err := changeLaunchAgent(context.Background(), root, "install", controllerLaunchAgent); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, ","); got != "print,bootout,bootstrap" {
		t.Fatalf("launchctl calls = %q", got)
	}
	got, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(newPlist) || string(got) == string(oldPlist) {
		t.Fatal("upgrade did not atomically install the new launch agent")
	}
}

func TestLaunchAgentUpgradeFailuresAreSafe(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || os.Geteuid() == 0 {
		t.Skip("launchd management is available only to a non-root Apple Silicon macOS user")
	}
	t.Run("bootout preserves old plist", func(t *testing.T) {
		root, plistPath, oldPlist, _ := prepareLaunchAgentUpgrade(t)
		sentinel := errors.New("bootout failed")
		launchctlCommand = func(_ context.Context, args ...string) error {
			if args[0] == "bootout" {
				return sentinel
			}
			return nil
		}
		if err := changeLaunchAgent(context.Background(), root, "install", controllerLaunchAgent); !errors.Is(err, sentinel) {
			t.Fatalf("install error = %v", err)
		}
		got, err := os.ReadFile(plistPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(oldPlist) {
			t.Fatal("bootout failure changed the old launch agent")
		}
	})
	t.Run("bootstrap keeps new plist and reports stopped", func(t *testing.T) {
		root, plistPath, _, newPlist := prepareLaunchAgentUpgrade(t)
		sentinel := errors.New("bootstrap failed")
		launchctlCommand = func(_ context.Context, args ...string) error {
			if args[0] == "bootstrap" {
				return sentinel
			}
			return nil
		}
		err := changeLaunchAgent(context.Background(), root, "install", controllerLaunchAgent)
		if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "remains stopped") {
			t.Fatalf("install error = %v", err)
		}
		got, readErr := os.ReadFile(plistPath)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(got) != string(newPlist) {
			t.Fatal("bootstrap failure did not retain the upgraded launch agent")
		}
	})
}

func prepareLaunchAgentUpgrade(t *testing.T) (root, plistPath string, oldPlist, newPlist []byte) {
	t.Helper()
	base := t.TempDir()
	bin := filepath.Join(base, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	machd := filepath.Join(bin, "machd")
	for path, contents := range map[string]string{machd: "machd", filepath.Join(bin, "mach-agent"): "agent"} {
		if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(base, "home")
	root = filepath.Join(base, "state")
	plistPath = filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	oldPlist, err = launchAgentPlist("/opt/homebrew/Cellar/mach/0.15.0/bin/machd", root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, oldPlist, 0o600); err != nil {
		t.Fatal(err)
	}
	resolvedMachd, err := filepath.EvalSymlinks(machd)
	if err != nil {
		t.Fatal(err)
	}
	newPlist, err = launchAgentPlist(filepath.Join(filepath.Dir(resolvedMachd), "machd"), root)
	if err != nil {
		t.Fatal(err)
	}
	previousExecutable := currentExecutable
	previousHome := currentUserHome
	previousLaunchctl := launchctlCommand
	currentExecutable = func() (string, error) { return machd, nil }
	currentUserHome = func() (string, error) { return home, nil }
	t.Cleanup(func() {
		currentExecutable = previousExecutable
		currentUserHome = previousHome
		launchctlCommand = previousLaunchctl
	})
	return root, plistPath, oldPlist, newPlist
}
