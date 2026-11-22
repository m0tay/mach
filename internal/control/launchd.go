package control

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
)

const launchdLabel = "com.machvm.go.controller"

var ErrLaunchdUnavailable = errors.New("launchd controller management requires Apple Silicon macOS")

func launchAgentPlist(executable, root string) ([]byte, error) {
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

func ChangeLaunchAgent(ctx context.Context, root, action string) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || os.Geteuid() == 0 {
		return ErrLaunchdUnavailable
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	expected, err := launchAgentPlist(executable, root)
	if err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Geteuid())
	service := domain + "/" + launchdLabel
	existing, _, err := readRegular(plistPath)
	if err == nil && !bytes.Equal(existing, expected) {
		return errors.New("existing launch agent uses a different executable or state directory")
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
			return fmt.Errorf("Mach controller launch agent is not installed: %w", os.ErrNotExist)
		}
		if runLaunchctl(ctx, "print", service) == nil {
			if action == "start" {
				return nil
			}
			if err := runLaunchctl(ctx, "bootout", service); err != nil {
				return err
			}
		}
		if action == "stop" {
			return ctx.Err()
		}
		return runLaunchctl(ctx, "bootstrap", domain, plistPath)
	case "install":
		if runLaunchctl(ctx, "print", service) == nil {
			if !present {
				return errors.New("launchd label is already loaded without its Mach plist")
			}
			return nil
		}
		if err := prepareSocketDirectory(SocketPath(root)); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
			return err
		}
		if !present {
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
		return runLaunchctl(ctx, "bootstrap", domain, plistPath)
	case "uninstall":
		if !present {
			if runLaunchctl(ctx, "print", service) == nil {
				return errors.New("launchd label is loaded without its Mach plist")
			}
			return ctx.Err()
		}
		if runLaunchctl(ctx, "print", service) == nil {
			if err := runLaunchctl(ctx, "bootout", service); err != nil {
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
		if !bytes.Equal(current, expected) {
			return errors.New("launch agent plist changed during uninstall")
		}
		return os.Remove(plistPath)
	default:
		return fmt.Errorf("unknown launchd action %q", action)
	}
}

func runLaunchctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, bytes.TrimSpace(out))
	}
	return nil
}
