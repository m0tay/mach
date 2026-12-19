//go:build e2e

// Package harness provides the small amount of process and state isolation
// shared by Mach's real-VM end-to-end tests.
package harness

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const (
	e1MinDisk   = 30 << 30
	e1MinMemory = 4 << 30
)

// Result is the complete result of one command run through an Env.
type Result struct {
	Stdout   string
	Stderr   string
	Code     int
	Duration time.Duration
}

// Env is one isolated Mach controller and state root.
type Env struct {
	t             *testing.T
	root          string
	run           string
	bin           string
	controller    *exec.Cmd
	controllerLog *os.File
	lock          *os.File
	dns           string
	proxy         string
	networkSocket string
	stdin         io.Reader
	tty           bool
	names         []string
	usedNames     map[string]struct{}
	nameSeq       uint32
	vmSlots       int
}

type options struct {
	keep          bool
	networkSocket string
}

// Option changes Start's test-run behavior.
type Option func(*options)

// KeepState keeps the private state root after a successful test.
func KeepState() Option { return func(o *options) { o.keep = true } }

// NetworkHelperSocket points the private controller at a test-owned
// mach-networkd socket. Without it the controller gets a private path with no
// helper behind it, so a run can never reach the host's real helper.
func NetworkHelperSocket(path string) Option {
	return func(o *options) { o.networkSocket = path }
}

// Capability is an optional host capability required by an e2e case.
type Capability string

const (
	Docker  Capability = "Docker"
	K3s     Capability = "K3s"
	Network Capability = "networking"
	Share   Capability = "/Users sharing"
)

var (
	e1BuildOnce sync.Once
	e1BuildErr  error
	e1Built     struct {
		machd, agent []byte
	}
	e1RunCounter uint32
	e1VMGate     = make(chan struct{}, 2)
	e1Statfs     = e1FreeDisk
	e1Memory     = e1FreeMemory
	e1TakeLock   = e1Lock
)

// Start runs the preflight, builds the cover-instrumented binaries once, and
// starts a foreground controller. It skips unless MACH_E2E=1.
func Start(t *testing.T, opts ...Option) *Env {
	t.Helper()
	if os.Getenv("MACH_E2E") != "1" {
		t.Skip("MACH_E2E=1 is required for e2e tests")
	}
	settings := options{}
	for _, option := range opts {
		option(&settings)
	}
	run := e1RunID()
	root := os.Getenv("MACH_HOME")
	if root == "" || strings.HasPrefix(filepath.Clean(root), "/private/tmp/mg/") {
		root = filepath.Join("/private/tmp", "me-"+run)
	}
	lock, err := e1Preflight(root)
	if err != nil {
		t.Fatalf("e2e preflight: %v", err)
	}

	e := &Env{t: t, root: root, run: run, lock: lock, networkSocket: settings.networkSocket}
	if e.networkSocket == "" {
		e.networkSocket = filepath.Join(root, "no-network-helper.sock")
	}
	e.bin = filepath.Join(root, "bin")
	if err := os.MkdirAll(filepath.Join(root, "cover"), 0o700); err != nil {
		e1StartFailure(t, e, fmt.Errorf("create e2e root: %w", err))
	}
	if err := e1InstallBinaries(e.bin); err != nil {
		e1StartFailure(t, e, fmt.Errorf("install e2e binaries: %w", err))
	}
	if err := e1LinkHostTools(filepath.Join(root, "hostbin")); err != nil {
		e1StartFailure(t, e, fmt.Errorf("link host tools: %w", err))
	}
	if err := e1SeedCache(root); err != nil {
		e1StartFailure(t, e, fmt.Errorf("seed e2e image cache: %w", err))
	}
	e.dns = e1FreeTCPAddress(t, "dns")
	e.proxy = e1FreeTCPAddress(t, "proxy")
	// The K3s relay port has no `config set` key; it lives in config.yaml as
	// k8s.port and must be private before the controller starts.
	port := e1FreeTCPAddress(t, "k3s")
	if err := e1WriteK3sPort(root, port); err != nil {
		e1StartFailure(t, e, fmt.Errorf("configure private K3s port: %w", err))
	}
	if err := e1StartController(e); err != nil {
		e1StartFailure(t, e, fmt.Errorf("start e2e controller: %w", err))
	}
	if result := e.Machctl("system", "status"); result.Code != 0 {
		e1StartFailure(t, e, fmt.Errorf("controller did not become ready: %s%s", result.Stdout, result.Stderr))
	}

	t.Cleanup(func() { e1Cleanup(e, settings.keep) })
	return e
}

// Name returns a short name owned by this e2e run.
func (e *Env) Name(suffix string) string {
	e.t.Helper()
	e.nameSeq++
	suffix = e1NamePart(suffix)
	if suffix == "" {
		suffix = strconv.FormatUint(uint64(e.nameSeq), 10)
	}
	name := "e2e-" + e.run + "-" + suffix
	if e.usedNames == nil {
		e.usedNames = make(map[string]struct{})
	}
	if _, exists := e.usedNames[name]; exists {
		for {
			e.nameSeq++
			candidate := name + "-" + strconv.FormatUint(uint64(e.nameSeq), 10)
			if _, exists := e.usedNames[candidate]; !exists {
				name = candidate
				break
			}
		}
	}
	e.usedNames[name] = struct{}{}
	return name
}

// Machctl runs machctl with isolated environment variables.
func (e *Env) Machctl(args ...string) Result { return e1Run(e, "machctl", args...) }

// Mach runs mach with isolated environment variables.
func (e *Env) Mach(args ...string) Result { return e1Run(e, "mach", args...) }

// MustMachctl fails the test with all output when machctl exits non-zero.
func (e *Env) MustMachctl(args ...string) Result {
	result := e.Machctl(args...)
	if result.Code != 0 {
		e.t.Fatalf("machctl %s exited %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), result.Code, result.Stdout, result.Stderr)
	}
	return result
}

// Stdin supplies the next command's stdin.
func (e *Env) Stdin(r io.Reader) *Env { e.stdin = r; return e }

// TTY makes the next command run on a pseudo-terminal.
func (e *Env) TTY() *Env { e.tty = true; return e }

// VM creates, starts, waits for, and schedules cleanup of an isolated VM.
func (e *Env) VM(distro string, opts ...VMOption) string {
	e.t.Helper()
	settings := vmOptions{cpus: 1, memory: 1024, disk: 8, isolated: true}
	for _, option := range opts {
		option(&settings)
	}
	name := e.Name(distro)
	select {
	case e1VMGate <- struct{}{}:
	default:
		e.t.Fatalf("e2e allows at most %d running VMs at once", cap(e1VMGate))
	}
	e.vmSlots++
	args := []string{"vm", "create", distro, "--name", name, "--cpus", strconv.FormatUint(uint64(settings.cpus), 10), "--memory", strconv.FormatUint(settings.memory, 10), "--disk", strconv.FormatUint(settings.disk, 10)}
	if settings.image != "" {
		args = append(args, "--image", settings.image)
	}
	if settings.shareUsers {
		args = append(args, "--share-users")
	}
	for _, share := range settings.shares {
		args = append(args, "--share", share)
	}
	if settings.isolated {
		args = append(args, "--isolated")
	}
	if settings.network != "" {
		args = append(args, "--network", settings.network)
	}
	if result := e.Machctl(args...); result.Code != 0 {
		e.vmSlots--
		<-e1VMGate
		e.t.Fatalf("create %s exited %d\nstdout:\n%s\nstderr:\n%s", name, result.Code, result.Stdout, result.Stderr)
	}
	e.names = append(e.names, name)
	if result := e.Machctl("vm", "start", name); result.Code != 0 {
		e.t.Fatalf("start %s exited %d\nstdout:\n%s\nstderr:\n%s", name, result.Code, result.Stdout, result.Stderr)
	}
	e.Eventually(10*time.Minute, func() error {
		result := e.Mach("-m", name, "true")
		if result.Code != 0 {
			return fmt.Errorf("guest not ready (exit %d): %s", result.Code, strings.TrimSpace(result.Stderr))
		}
		return nil
	})
	return name
}

type vmOptions struct {
	cpus         uint32
	memory, disk uint64
	image        string
	isolated     bool
	shareUsers   bool
	shares       []string
	network      string
}

// VMOption changes the default VM fixture.
type VMOption func(*vmOptions)

// CPUs sets the VM CPU count.
func CPUs(n uint32) VMOption { return func(o *vmOptions) { o.cpus = n } }

// MemoryMiB sets the VM memory size.
func MemoryMiB(n uint64) VMOption { return func(o *vmOptions) { o.memory = n } }

// DiskGiB sets the VM disk size.
func DiskGiB(n uint64) VMOption { return func(o *vmOptions) { o.disk = n } }

// Image selects an explicit VM image.
func Image(path string) VMOption { return func(o *vmOptions) { o.image = path } }

// SharedUsers enables the host /Users share for a VM.
func SharedUsers() VMOption { return func(o *vmOptions) { o.isolated, o.shareUsers = false, true } }

// Shares adds host shares, each "PATH" (writable) or "PATH:ro".
func Shares(shares ...string) VMOption {
	return func(o *vmOptions) { o.isolated, o.shares = false, append(o.shares, shares...) }
}

// NamedNetwork attaches the VM to a helper network instead of NAT.
func NamedNetwork(name string) VMOption {
	return func(o *vmOptions) { o.isolated, o.network = false, name }
}

// TUI starts bare machctl inside a private tmux server.
func (e *Env) TUI(width, height int) *TUI {
	e.t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		e.t.Skip("tmux is required for TUI e2e tests")
	}
	server := "mach-e2e-" + e.run
	session := "tui-" + e.run
	cmd := exec.Command("tmux", "-L", server, "new-session", "-d", "-s", session, "-x", strconv.Itoa(width), "-y", strconv.Itoa(height), e.bin+"/machctl")
	cmd.Env = e1Env(e)
	if output, err := cmd.CombinedOutput(); err != nil {
		e.t.Fatalf("start tmux TUI: %v: %s", err, output)
	}
	u := &TUI{t: e.t, server: server, session: session, env: e}
	e.t.Cleanup(func() { u.close() })
	return u
}

// TUI is a private tmux-backed machctl dashboard.
type TUI struct {
	t               *testing.T
	server, session string
	env             *Env
}

// Send sends tmux key names such as Enter or C-c.
func (u *TUI) Send(keys ...string) {
	u.t.Helper()
	args := append([]string{"send-keys", "-t", u.session}, keys...)
	u.e1Tmux(args...)
}

// Type types literal text into the dashboard.
func (u *TUI) Type(s string) {
	u.t.Helper()
	if s != "" {
		u.e1Tmux("send-keys", "-l", "-t", u.session, s)
	}
}

// Screen returns the current dashboard contents.
func (u *TUI) Screen() string {
	u.t.Helper()
	return u.e1TmuxOutput("capture-pane", "-p", "-J", "-t", u.session)
}

// WaitFor waits for text to appear in the dashboard, failing after d.
func (u *TUI) WaitFor(substr string, d time.Duration) {
	u.t.Helper()
	deadline := time.Now().Add(d)
	for {
		screen := u.Screen()
		if strings.Contains(screen, substr) {
			return
		}
		if time.Now().After(deadline) {
			u.t.Fatalf("TUI did not show %q within %s; screen:\n%s", substr, d, screen)
		}
		timer := time.NewTimer(50 * time.Millisecond)
		<-timer.C
	}
}

// Eventually retries f with bounded backoff until it succeeds or d expires.
func (e *Env) Eventually(d time.Duration, f func() error) {
	e.t.Helper()
	deadline := time.Now().Add(d)
	delay := 10 * time.Millisecond
	var last error
	for {
		if err := f(); err == nil {
			return
		} else {
			last = err
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("eventually: %v", last)
		}
		timer := time.NewTimer(delay)
		<-timer.C
		if delay < 250*time.Millisecond {
			delay *= 2
		}
	}
}

// Require skips a case when the host cannot provide capability.
func Require(t *testing.T, capability Capability) {
	t.Helper()
	if os.Getenv("MACH_E2E") != "1" {
		t.Skip("MACH_E2E=1 is required for e2e tests")
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skipf("%s requires Apple Silicon macOS", capability)
	}
	switch capability {
	case Docker:
		if _, err := exec.LookPath("docker"); err != nil {
			t.Skip("Docker CLI is unavailable")
		}
	case Share:
		if _, err := os.Stat("/Users"); err != nil {
			t.Skip("/Users is unavailable")
		}
	case K3s, Network:
	default:
		t.Fatalf("unknown e2e capability %q", capability)
	}
}

func (u *TUI) e1Tmux(args ...string) {
	if _, err := u.e1TmuxResult(args...); err != nil {
		u.t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
}
func (u *TUI) e1TmuxOutput(args ...string) string {
	output, err := u.e1TmuxResult(args...)
	if err != nil {
		u.t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
	return string(output)
}
func (u *TUI) e1TmuxResult(args ...string) ([]byte, error) {
	command := exec.Command("tmux", append([]string{"-L", u.server}, args...)...)
	return command.CombinedOutput()
}
func (u *TUI) close() {
	_, _ = u.e1TmuxResult("kill-session", "-t", u.session)
	_, _ = u.e1TmuxResult("kill-server")
}

func e1Run(e *Env, name string, args ...string) Result {
	e.t.Helper()
	return e1RunPath(e, e.bin+"/"+name, args...)
}

func e1RunPath(e *Env, path string, args ...string) Result {
	e.t.Helper()
	started := time.Now()
	command := exec.Command(path, args...)
	command.Env = e1Env(e)
	input := e.stdin
	tty := e.tty
	e.stdin, e.tty = nil, false
	if !tty {
		var stdout, stderr bytes.Buffer
		command.Stdin, command.Stdout, command.Stderr = input, &stdout, &stderr
		err := command.Run()
		return e1Result(stdout.String(), stderr.String(), err, started)
	}
	// A 0x0 pty is rejected by mach; give it an ordinary terminal size.
	ptmx, err := pty.StartWithSize(command, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		return Result{Stderr: err.Error(), Code: 1, Duration: time.Since(started)}
	}
	if input != nil {
		go func() { _, _ = io.Copy(ptmx, input) }()
	}
	output, readErr := io.ReadAll(ptmx)
	_ = ptmx.Close()
	if readErr != nil && err == nil {
		err = readErr
	}
	err = command.Wait()
	return e1Result(string(output), "", err, started)
}

func e1Result(stdout, stderr string, err error, started time.Time) Result {
	code := 0
	if err != nil {
		code = 1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
	}
	return Result{Stdout: stdout, Stderr: stderr, Code: code, Duration: time.Since(started)}
}

func e1Env(e *Env) []string {
	values := append([]string(nil), os.Environ()...)
	values = e1SetEnv(values, "MACH_HOME", e.root)
	values = e1SetEnv(values, "HOME", filepath.Join(e.root, "home"))
	values = e1SetEnv(values, "DOCKER_CONFIG", filepath.Join(e.root, "home", ".docker"))
	values = e1SetEnv(values, "KUBECONFIG", filepath.Join(e.root, "home", ".kube", "config"))
	values = e1SetEnv(values, "MACH_DNS_ADDRESS", e.dns)
	values = e1SetEnv(values, "MACH_PROXY_ADDRESS", e.proxy)
	values = e1SetEnv(values, "MACH_NETWORK_SOCKET", e.networkSocket)
	values = e1SetEnv(values, "GOCOVERDIR", filepath.Join(e.root, "cover"))
	// hostbin holds only symlinks to docker and kubectl: the directories
	// they live in may also hold the user's installed mach.
	values = e1SetEnv(values, "PATH", e.bin+":"+filepath.Join(e.root, "hostbin")+":/usr/bin:/bin:/usr/sbin:/sbin")
	return values
}

func e1SetEnv(values []string, key, value string) []string {
	prefix := key + "="
	filtered := values[:0]
	for _, valueWithKey := range values {
		if !strings.HasPrefix(valueWithKey, prefix) {
			filtered = append(filtered, valueWithKey)
		}
	}
	return append(filtered, prefix+value)
}

func e1StartController(e *Env) error {
	if err := os.MkdirAll(filepath.Join(e.root, "home", ".docker"), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(e.root, "home", ".kube"), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(e.root, "controller.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	e.controllerLog = log
	e.controller = exec.Command(e.bin + "/machd")
	e.controller.Env = e1Env(e)
	e.controller.Stdout, e.controller.Stderr = log, log
	if err := e.controller.Start(); err != nil {
		log.Close()
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if result := e.Machctl("system", "status"); result.Code == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("controller socket did not become ready")
		}
		timer := time.NewTimer(25 * time.Millisecond)
		<-timer.C
	}
}

func e1StartFailure(t *testing.T, e *Env, err error) {
	e1StopController(e)
	e1Close(e.lock)
	_ = os.RemoveAll(e.root)
	t.Fatalf("%v", err)
}

func e1Cleanup(e *Env, keep bool) {
	keep = keep || os.Getenv("MACH_E2E_KEEP") == "1"
	for index := len(e.names) - 1; index >= 0; index-- {
		name := e.names[index]
		_ = e.Machctl("vm", "stop", name)
		_ = e.Machctl("vm", "rm", name)
	}
	for ; e.vmSlots > 0; e.vmSlots-- {
		<-e1VMGate
	}
	e1StopController(e)
	failed := e.t.Failed()
	if cover := os.Getenv("GOCOVERDIR"); cover != "" {
		_ = e1CopyDir(filepath.Join(e.root, "cover"), filepath.Join(cover, e.run))
	}
	if failed {
		if path := e1Artifacts(e); path != "" {
			e.t.Logf("e2e artifacts: %s", path)
		}
	}
	if !keep && !failed {
		_ = os.RemoveAll(e.root)
	} else {
		e.t.Logf("e2e state retained at %s", e.root)
	}
	e1Close(e.lock)
}

func e1StopController(e *Env) {
	if e.controller == nil || e.controller.Process == nil {
		e1Close(e.controllerLog)
		return
	}
	_ = e.controller.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- e.controller.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = e.controller.Process.Kill()
		<-done
	}
	e1Close(e.controllerLog)
	e.controller = nil
}

func e1Artifacts(e *Env) string {
	dest := filepath.Join(e1RepoRoot(), "tests", "e2e", "artifacts", e.run)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return ""
	}
	if err := e1CopyDir(filepath.Join(e.root, "logs"), filepath.Join(dest, "logs")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if entries, err := os.ReadDir(filepath.Join(e.root, "run")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".log") {
				_ = e1CopyFile(filepath.Join(e.root, "run", entry.Name()), filepath.Join(dest, "run", entry.Name()))
			}
		}
	}
	_ = e1CopyFile(filepath.Join(e.root, "controller.log"), filepath.Join(dest, "controller.log"))
	return dest
}

func e1CopyDir(source, dest string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, relative)
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		return e1CopyFile(path, target)
	})
}

func e1CopyFile(source, dest string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	return os.WriteFile(dest, data, 0o600)
}

func e1Preflight(root string) (*os.File, error) {
	resolved, err := e1Resolve(root)
	if err != nil {
		return nil, err
	}
	if !e1UnderTempRoot(resolved) {
		return nil, fmt.Errorf("MACH_HOME %q is outside /private/tmp/me-*", root)
	}
	realHome, err := e1RealHome()
	if err != nil {
		return nil, err
	}
	realMach, err := e1Resolve(filepath.Join(realHome, ".mach"))
	if err != nil {
		return nil, err
	}
	if resolved == realMach {
		return nil, errors.New("MACH_HOME resolves to the real ~/.mach")
	}
	realSocket, _ := e1Resolve(filepath.Join(realMach, "run", "machd.sock"))
	targetSocket, _ := e1Resolve(filepath.Join(resolved, "run", "machd.sock"))
	if targetSocket == realSocket {
		return nil, errors.New("private controller socket targets the real controller socket")
	}
	if disk, err := e1Statfs("/private/tmp"); err != nil {
		return nil, fmt.Errorf("stat free disk: %w", err)
	} else if disk < e1MinDisk {
		return nil, fmt.Errorf("free disk is %d bytes; need at least %d", disk, e1MinDisk)
	}
	if memory := e1Memory(); memory < e1MinMemory {
		return nil, fmt.Errorf("free memory is %d bytes; need at least %d", memory, e1MinMemory)
	}
	lock, err := e1TakeLock("/private/tmp/me.lock")
	if err != nil {
		return nil, fmt.Errorf("take /private/tmp/me.lock: %w", err)
	}
	return lock, nil
}

func e1UnderTempRoot(path string) bool {
	relative, err := filepath.Rel("/private/tmp", path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return false
	}
	first := strings.Split(relative, string(filepath.Separator))[0]
	run := strings.TrimPrefix(first, "me-")
	return strings.HasPrefix(first, "me-") && len(run) > 0 && len(run) <= 6
}

func e1Resolve(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	parts := []string{}
	current := absolute
	for {
		resolved, resolveErr := filepath.EvalSymlinks(current)
		if resolveErr == nil {
			for index := len(parts) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, parts[index])
			}
			return filepath.Clean(resolved), nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", resolveErr
		}
		parts = append(parts, filepath.Base(current))
		current = parent
	}
}

func e1RealHome() (string, error) {
	current, err := user.Current()
	if err != nil {
		return "", err
	}
	return e1Resolve(current.HomeDir)
}
func e1FreeDisk(path string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}

func e1FreeMemory() uint64 {
	if runtime.GOOS == "darwin" {
		return e1DarwinFreeMemory()
	}
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "MemAvailable:" {
			value, _ := strconv.ParseUint(fields[1], 10, 64)
			return value * 1024
		}
	}
	return 0
}

func e1DarwinFreeMemory() uint64 {
	output, err := exec.Command("/usr/bin/vm_stat").Output()
	if err != nil {
		return 0
	}
	pageSize := uint64(4096)
	var pages uint64
	for _, line := range strings.Split(string(output), "\n") {
		if strings.HasPrefix(line, "Mach Virtual Memory Statistics") {
			if index := strings.Index(line, "page size of "); index >= 0 {
				fields := strings.Fields(line[index+len("page size of "):])
				if len(fields) > 0 {
					value, _ := strconv.ParseUint(fields[0], 10, 64)
					if value > 0 {
						pageSize = value
					}
				}
			}
		}
		fields := strings.Fields(strings.TrimSuffix(line, "."))
		if len(fields) < 3 || fields[0] != "Pages" {
			continue
		}
		kind := strings.TrimSuffix(fields[1], ":")
		if kind != "free" && kind != "inactive" && kind != "speculative" && kind != "purgeable" {
			continue
		}
		value, _ := strconv.ParseUint(strings.TrimSuffix(fields[len(fields)-1], "."), 10, 64)
		pages += value
	}
	return pages * pageSize
}

func e1Lock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
func e1Close(file *os.File) {
	if file != nil {
		_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
		_ = file.Close()
	}
}

func e1RunID() string {
	var data [3]byte
	if _, err := rand.Read(data[:]); err == nil {
		return fmt.Sprintf("%x", data[:])
	}
	counter := atomic.AddUint32(&e1RunCounter, 1)
	return fmt.Sprintf("%06x", counter&0xffffff)
}
func e1NamePart(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
func e1FreeTCPAddress(t *testing.T, label string) string {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve %s port: %v", label, err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	return address
}
func e1RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func e1InstallBinaries(dir string) error {
	e1BuildOnce.Do(func() {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			e1BuildErr = err
			return
		}
		version, err := os.ReadFile(filepath.Join(e1RepoRoot(), "VERSION"))
		if err != nil {
			e1BuildErr = err
			return
		}
		ldflags := "-X github.com/m0tay/mach/internal/version.Version=" + strings.TrimSpace(string(version))
		// machd is cover-instrumented; the guest agent sits beside it as in `just build`.
		targets := []struct {
			goos, out, pkg string
			cover          bool
		}{
			{"darwin", "machd", "./cmd/mach", true},
			{"linux", "mach-agent", "./cmd/mach-agent", false},
		}
		for _, target := range targets {
			args := []string{"build", "-buildvcs=false", "-trimpath", "-ldflags=" + ldflags}
			if target.cover {
				args = append(args, "-cover")
			}
			build := exec.Command("go", append(args, "-o", filepath.Join(dir, target.out), target.pkg)...)
			build.Dir = e1RepoRoot()
			build.Env = e1SetEnv(e1SetEnv(e1BuildEnv(), "GOOS", target.goos), "GOARCH", "arm64")
			if output, err := build.CombinedOutput(); err != nil {
				e1BuildErr = fmt.Errorf("go build %s: %w: %s", target.out, err, output)
				return
			}
		}
		if runtime.GOOS == "darwin" {
			sign := exec.Command("/usr/bin/codesign", "--force", "--timestamp=none", "--entitlements", filepath.Join(e1RepoRoot(), "entitlements.plist"), "--sign", "-", filepath.Join(dir, "machd"))
			if output, err := sign.CombinedOutput(); err != nil {
				e1BuildErr = fmt.Errorf("codesign: %w: %s", err, output)
				return
			}
		}
		if e1Built.machd, e1BuildErr = os.ReadFile(filepath.Join(dir, "machd")); e1BuildErr != nil {
			return
		}
		e1Built.agent, e1BuildErr = os.ReadFile(filepath.Join(dir, "mach-agent"))
	})
	if e1BuildErr != nil {
		return e1BuildErr
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"machd": e1Built.machd, "mach-agent": e1Built.agent} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if err := os.WriteFile(path, data, 0o755); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{"machctl", "mach"} {
		link := filepath.Join(dir, name)
		_ = os.Remove(link)
		if err := os.Symlink("machd", link); err != nil {
			return err
		}
	}
	return nil
}

func e1BuildEnv() []string {
	values := append([]string(nil), os.Environ()...)
	values = e1SetEnv(values, "CGO_ENABLED", "0")
	values = e1SetEnv(values, "GOFLAGS", "-mod=mod")
	values = e1SetEnv(values, "GOPROXY", "off")
	return values
}

func e1SeedCache(root string) error {
	home, err := e1RealHome()
	if err != nil {
		return err
	}
	source := filepath.Join(home, ".mach", "cache")
	if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	dest := filepath.Join(root, "cache")
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "darwin" {
		return nil
	}
	command := exec.Command("/bin/cp", "-cR", filepath.Join(source, "."), dest)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("cp -c cache: %w: %s", err, output)
	}
	return nil
}

func e1WriteK3sPort(root, address string) error {
	port := strings.TrimPrefix(address, "127.0.0.1:")
	return os.WriteFile(filepath.Join(root, "config.yaml"), []byte("k8s:\n  port: "+port+"\n"), 0o600)
}

// e1LinkHostTools exposes the host docker and kubectl CLIs (which machctl
// drives for context handoff) without the rest of their directories.
func e1LinkHostTools(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"docker", "kubectl"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if path, err = filepath.Abs(path); err != nil {
			return err
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
