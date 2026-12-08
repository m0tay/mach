package control

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
)

const (
	launchdLabel     = "com.machvm.go.controller"
	menuLaunchdLabel = "com.machvm.go.menu"
)

var ErrLaunchdUnavailable = errors.New("launchd management requires Apple Silicon macOS")

var (
	currentExecutable = os.Executable
	currentUserHome   = os.UserHomeDir
	launchctlCommand  = runLaunchctl
	launchdAvailable  = func() bool { return runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && os.Geteuid() != 0 }
)

func launchAgentPlist(executable, root string) ([]byte, error) {
	logPath, err := filepath.Abs(filepath.Join(root, "logs", "machd.stderr.log"))
	if err != nil {
		return nil, err
	}
	var data bytes.Buffer
	data.WriteString(xml.Header)
	data.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + launchdLabel + `</string>
<key>Program</key><string>`)
	for _, part := range []struct{ value, suffix string }{
		{executable, `</string>
<key>ProgramArguments</key><array><string>machd</string></array>
<key>EnvironmentVariables</key><dict><key>MACH_HOME</key><string>`},
		{root, `</string></dict>
<key>StandardErrorPath</key><string>`},
		{logPath, `</string>
<key>StandardOutPath</key><string>`},
		{logPath, `</string>
<key>Sockets</key><dict><key>Control</key><dict>
<key>SockPathName</key><string>`},
		{SocketPath(root), `</string>
<key>SockPathMode</key><integer>384</integer>
</dict></dict></dict></plist>
`},
	} {
		if err := xml.EscapeText(&data, []byte(part.value)); err != nil {
			return nil, err
		}
		data.WriteString(part.suffix)
	}
	return data.Bytes(), nil
}

func menuLaunchAgentPlist(executable, root string) ([]byte, error) {
	var data bytes.Buffer
	data.WriteString(xml.Header)
	data.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + menuLaunchdLabel + `</string>
<key>Program</key><string>`)
	for _, part := range []struct{ value, suffix string }{
		{executable, `</string>
<key>ProgramArguments</key><array><string>machd</string><string>menu-worker</string></array>
<key>EnvironmentVariables</key><dict><key>MACH_HOME</key><string>`},
		{root, `</string></dict>
<key>ProcessType</key><string>Interactive</string>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
</dict></plist>
`},
	} {
		if err := xml.EscapeText(&data, []byte(part.value)); err != nil {
			return nil, err
		}
		data.WriteString(part.suffix)
	}
	return data.Bytes(), nil
}

type launchAgentSpec struct {
	label string
	role  string
	plist func(string, string) ([]byte, error)
}

var changeLaunchAgentJob = changeLaunchAgent

var controllerLaunchAgent = launchAgentSpec{launchdLabel, "controller", launchAgentPlist}
var menuLaunchAgent = launchAgentSpec{menuLaunchdLabel, "menu", menuLaunchAgentPlist}

// ChangeLaunchAgents applies one system lifecycle action to the controller and
// menu jobs. Startup is controller-first; shutdown is menu-first.
func ChangeLaunchAgents(ctx context.Context, root, action string) error {
	change := func(spec launchAgentSpec, jobAction string, optional bool) error {
		err := changeLaunchAgentJob(ctx, root, jobAction, spec)
		if optional && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	switch action {
	case "install", "start":
		if err := change(controllerLaunchAgent, action, false); err != nil {
			return err
		}
		return change(menuLaunchAgent, action, false)
	case "stop":
		if err := change(menuLaunchAgent, action, true); err != nil {
			return err
		}
		return change(controllerLaunchAgent, action, false)
	case "restart":
		if err := change(menuLaunchAgent, "stop", true); err != nil {
			return err
		}
		if err := change(controllerLaunchAgent, action, false); err != nil {
			return err
		}
		return change(menuLaunchAgent, "start", false)
	case "uninstall":
		if err := change(menuLaunchAgent, action, true); err != nil {
			return err
		}
		return change(controllerLaunchAgent, action, false)
	default:
		return fmt.Errorf("unknown launchd action %q", action)
	}
}

func changeLaunchAgent(ctx context.Context, root, action string, spec launchAgentSpec) error {
	if !launchdAvailable() {
		return ErrLaunchdUnavailable
	}
	executable, err := currentExecutable()
	if err != nil {
		return err
	}
	executable, err = canonicalMachdExecutable(executable)
	if err != nil {
		return err
	}
	home, err := currentUserHome()
	if err != nil {
		return err
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", spec.label+".plist")
	expected, err := spec.plist(executable, root)
	if err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Geteuid())
	service := domain + "/" + spec.label
	existing, _, err := readRegular(plistPath)
	upgrade := false
	if err == nil && !bytes.Equal(existing, expected) {
		if _, owned := ownedLaunchAgentProgramFor(existing, root, spec.plist); !owned {
			return errors.New("existing launch agent uses a different executable or state directory")
		}
		upgrade = true
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	present := err == nil
	if err := ctx.Err(); err != nil {
		return err
	}
	switch action {
	case "start", "stop", "restart":
		if !present {
			return fmt.Errorf("Mach %s launch agent is not installed: %w", spec.role, os.ErrNotExist)
		}
		if upgrade && action != "stop" {
			return fmt.Errorf("Mach %s launch agent uses an older executable; run machctl system install to upgrade it", spec.role)
		}
		if launchctlCommand(ctx, "print", service) == nil {
			if action == "start" {
				return nil
			}
			if err := launchctlCommand(ctx, "bootout", service); err != nil {
				return err
			}
		}
		if action == "stop" {
			return ctx.Err()
		}
		return launchctlCommand(ctx, "bootstrap", domain, plistPath)
	case "install":
		if upgrade {
			// Complete all fallible directory preparation before stopping the old job.
			if spec.label == launchdLabel {
				if err := prepareSocketDirectory(SocketPath(root)); err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Join(root, "logs"), 0o700); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
				return err
			}
		}
		loaded := launchctlCommand(ctx, "print", service) == nil
		if loaded {
			if !present {
				return errors.New("launchd label is already loaded without its Mach plist")
			}
			if !upgrade {
				return nil
			}
			if err := launchctlCommand(ctx, "bootout", service); err != nil {
				return err
			}
		}
		if !upgrade {
			if spec.label == launchdLabel {
				if err := prepareSocketDirectory(SocketPath(root)); err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Join(root, "logs"), 0o700); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
				return err
			}
		}
		if upgrade {
			if err := atomicWrite(plistPath, expected, 0o600); err != nil {
				if loaded {
					return fmt.Errorf("%s remains stopped after launch agent upgrade write failed: %w", spec.role, err)
				}
				return err
			}
		} else if !present {
			temporary, err := os.CreateTemp(filepath.Dir(plistPath), ".mach-launchd-*")
			if err != nil {
				return err
			}
			defer os.Remove(temporary.Name())
			_, writeErr := temporary.Write(expected)
			if err := errors.Join(writeErr, temporary.Close()); err != nil {
				return err
			}
			if err := os.Link(temporary.Name(), plistPath); err != nil {
				return err
			}
		}
		if err := launchctlCommand(ctx, "bootstrap", domain, plistPath); err != nil {
			if upgrade {
				return fmt.Errorf("%s remains stopped after launch agent upgrade: %w", spec.role, err)
			}
			return err
		}
		return nil
	case "uninstall":
		if !present {
			if launchctlCommand(ctx, "print", service) == nil {
				return errors.New("launchd label is loaded without its Mach plist")
			}
			return ctx.Err()
		}
		if launchctlCommand(ctx, "print", service) == nil {
			if err := launchctlCommand(ctx, "bootout", service); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		current, _, err := readRegular(plistPath)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, existing) {
			return errors.New("launch agent plist changed during uninstall")
		}
		return os.Remove(plistPath)
	default:
		return fmt.Errorf("unknown launchd action %q", action)
	}
}

// canonicalMachdExecutable returns the stable path launchd should retain across
// invocations through the mach and machctl aliases. A valid installation keeps
// the real machd and its guest agent together.
func canonicalMachdExecutable(invoked string) (string, error) {
	resolved, err := filepath.EvalSymlinks(invoked)
	if err != nil {
		return "", fmt.Errorf("resolve current executable: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return "", errors.New("current executable is not an executable regular file")
	}

	dir := filepath.Dir(resolved)
	machd := filepath.Join(dir, "machd")
	machdInfo, err := os.Lstat(machd)
	if err != nil || (!machdInfo.Mode().IsRegular() && machdInfo.Mode()&os.ModeSymlink == 0) {
		return "", errors.New("packaged machd is missing or has an unsupported file type")
	}
	canonical, err := filepath.EvalSymlinks(machd)
	if err != nil || canonical != resolved {
		return "", errors.New("current executable is not the packaged machd")
	}
	if machdInfo.Mode()&os.ModeSymlink != 0 && filepath.Base(resolved) != ".mach-real" {
		return "", errors.New("packaged machd symlink is supported only for the Nix .mach-real layout")
	}
	agentInfo, err := os.Lstat(filepath.Join(dir, "mach-agent"))
	if err != nil || !agentInfo.Mode().IsRegular() || agentInfo.Mode()&0o111 == 0 {
		return "", errors.New("packaged mach-agent is missing or not executable")
	}
	return machd, nil
}

func launchAgentProgram(data []byte) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	pendingProgram := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "key":
			var key string
			if err := decoder.DecodeElement(&key, &start); err != nil {
				return "", err
			}
			pendingProgram = key == "Program"
		case "string":
			var value string
			if err := decoder.DecodeElement(&value, &start); err != nil {
				return "", err
			}
			if pendingProgram && value != "" {
				return value, nil
			}
			pendingProgram = false
		default:
			pendingProgram = false
		}
	}
	return "", errors.New("launch agent plist has no Program")
}

func ownedLaunchAgentProgram(data []byte, root string) (string, bool) {
	return ownedLaunchAgentProgramFor(data, root, launchAgentPlist)
}

func ownedLaunchAgentProgramFor(data []byte, root string, plist func(string, string) ([]byte, error)) (string, bool) {
	program, err := launchAgentProgram(data)
	if err != nil || !filepath.IsAbs(program) {
		return "", false
	}
	switch filepath.Base(program) {
	case "machd", ".mach-real", "mach", "machctl":
	default:
		return "", false
	}
	expected, err := plist(program, root)
	return program, err == nil && bytes.Equal(data, expected)
}

func runLaunchctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, bytes.TrimSpace(out))
	}
	return nil
}
