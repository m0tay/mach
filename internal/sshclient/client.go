package sshclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxDiagnostic = 64 << 10

var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

type TrustMode uint8

const (
	TrustPinned TrustMode = iota
	TrustNew
)

type Config struct {
	StateRoot      string
	MachineID      string
	Host           netip.Addr
	User           string
	ConnectTimeout time.Duration
}

type runner func(context.Context, string, []string, io.Reader) ([]byte, []byte, error)

type Client struct {
	config Config
	run    runner
}

func New(config Config) (*Client, error) {
	if err := validateConfig(config); err != nil {
		return nil, err
	}
	return &Client{config: config, run: runCommand}, nil
}

func validateConfig(config Config) error {
	if !filepath.IsAbs(config.StateRoot) {
		return errors.New("SSH state root must be absolute")
	}
	if !safeName.MatchString(config.MachineID) || !safeName.MatchString(config.User) {
		return errors.New("SSH machine ID and user must use safe bounded names")
	}
	if !config.Host.IsValid() || config.Host.IsUnspecified() || config.Host.IsMulticast() {
		return errors.New("SSH host must be a concrete unicast IP address")
	}
	if config.ConnectTimeout <= 0 || config.ConnectTimeout > 30*time.Second {
		return errors.New("SSH connect timeout must be between zero and 30 seconds")
	}
	return validateIdentity(config.StateRoot)
}

func validateIdentity(root string) error {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("inspect SSH state root: %w", err)
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("SSH state root must be a real directory")
	}
	sshDirectory := filepath.Join(root, "ssh")
	info, err := os.Lstat(sshDirectory)
	if err != nil {
		return fmt.Errorf("inspect Mach SSH directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return errors.New("Mach SSH directory must be a real private directory")
	}
	identity := filepath.Join(sshDirectory, "id_ed25519")
	info, err = os.Lstat(identity)
	if err != nil {
		return fmt.Errorf("inspect Mach SSH identity: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("Mach SSH identity must be a real private file")
	}
	knownHosts := filepath.Join(sshDirectory, "known_hosts")
	info, err = os.Lstat(knownHosts)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect Mach known_hosts: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("Mach known_hosts must be a real private file")
	}
	return nil
}

func (client *Client) Args(mode TrustMode) ([]string, error) {
	if err := validateConfig(client.config); err != nil {
		return nil, err
	}
	knownHosts := filepath.Join(client.config.StateRoot, "ssh", "known_hosts")
	if mode == TrustPinned {
		if _, err := os.Lstat(knownHosts); err != nil {
			return nil, errors.New("SSH host key has not been pinned")
		}
	} else if mode == TrustNew {
		file, err := os.OpenFile(knownHosts, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			err = file.Close()
		} else if errors.Is(err, os.ErrExist) {
			err = nil
		}
		if err != nil {
			return nil, fmt.Errorf("prepare private SSH host-key pins: %w", err)
		}
		if err := validateIdentity(client.config.StateRoot); err != nil {
			return nil, err
		}
	} else {
		return nil, errors.New("invalid SSH trust mode")
	}
	strict := "yes"
	if mode == TrustNew {
		strict = "accept-new"
	}
	seconds := max(1, int(client.config.ConnectTimeout.Round(time.Second)/time.Second))
	return []string{
		"-F", "/dev/null",
		"-o", "BatchMode=yes",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "ForwardAgent=no",
		"-o", "PasswordAuthentication=no",
		"-o", "KbdInteractiveAuthentication=no",
		"-o", "PreferredAuthentications=publickey",
		"-o", "StrictHostKeyChecking=" + strict,
		"-o", "UserKnownHostsFile=" + knownHosts,
		"-o", "HostKeyAlias=mach-" + client.config.MachineID,
		"-o", "ConnectTimeout=" + strconv.Itoa(seconds),
		"-o", "LogLevel=ERROR",
		"-i", filepath.Join(client.config.StateRoot, "ssh", "id_ed25519"),
		client.config.User + "@" + client.config.Host.String(),
	}, nil
}

func (client *Client) Run(ctx context.Context, mode TrustMode, arguments ...string) ([]byte, error) {
	if len(arguments) == 0 {
		return nil, errors.New("SSH command must not be empty")
	}
	quoted := make([]string, len(arguments))
	for index, argument := range arguments {
		if strings.ContainsRune(argument, 0) {
			return nil, errors.New("SSH command arguments must not contain NUL")
		}
		quoted[index] = quote(argument)
	}
	return client.runSSH(ctx, mode, nil, "exec "+strings.Join(quoted, " "))
}

func (client *Client) RunScript(ctx context.Context, mode TrustMode, script []byte) ([]byte, error) {
	if len(script) == 0 || len(script) > 4<<20 {
		return nil, errors.New("SSH bootstrap script must be between 1 byte and 4 MiB")
	}
	return client.runSSH(ctx, mode, bytes.NewReader(script), "exec /bin/sh -seu")
}

func (client *Client) WriteFile(ctx context.Context, mode TrustMode, path string, data []byte, permissions os.FileMode) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n\x00") {
		return errors.New("SSH upload path must be a clean absolute guest path")
	}
	if len(data) == 0 || len(data) > 32<<20 {
		return errors.New("SSH upload must be between 1 byte and 32 MiB")
	}
	if permissions != 0o600 && permissions != 0o644 && permissions != 0o755 {
		return errors.New("SSH upload permissions are not allowed")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	temporary := path + ".mach-new-" + client.config.MachineID
	command := "set -eu; umask 077; temporary=" + quote(temporary) + "; " +
		"trap 'rm -f -- \"$temporary\"' EXIT; cat > \"$temporary\"; " +
		"printf '%s  %s\\n' " + quote(digest) + " \"$temporary\" | sha256sum -c - >/dev/null; " +
		"chmod " + strconv.FormatUint(uint64(permissions.Perm()), 8) + " \"$temporary\"; " +
		"mv -f -- \"$temporary\" " + quote(path) + "; trap - EXIT"
	_, err := client.runSSH(ctx, mode, bytes.NewReader(data), command)
	return err
}

func (client *Client) runSSH(ctx context.Context, mode TrustMode, input io.Reader, command string) ([]byte, error) {
	args, err := client.Args(mode)
	if err != nil {
		return nil, err
	}
	args = append(args, command)
	stdout, stderr, err := client.run(ctx, "/usr/bin/ssh", args, input)
	if err != nil {
		message := strings.TrimSpace(string(stderr))
		if message == "" {
			message = err.Error()
		}
		return nil, fmt.Errorf("SSH command failed: %s", message)
	}
	return stdout, nil
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func runCommand(ctx context.Context, name string, args []string, input io.Reader) ([]byte, []byte, error) {
	command := exec.CommandContext(ctx, name, args...)
	command.Stdin = input
	var stdout, stderr limitedBuffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

type limitedBuffer struct {
	data      bytes.Buffer
	truncated bool
}

func (buffer *limitedBuffer) Write(data []byte) (int, error) {
	original := len(data)
	remaining := maxDiagnostic - buffer.data.Len()
	if remaining > 0 {
		buffer.data.Write(data[:min(remaining, len(data))])
	}
	buffer.truncated = buffer.truncated || original > remaining
	return original, nil
}

func (buffer *limitedBuffer) Bytes() []byte {
	result := bytes.Clone(buffer.data.Bytes())
	if buffer.truncated {
		result = append(result, []byte("\n[output truncated]")...)
	}
	return result
}
