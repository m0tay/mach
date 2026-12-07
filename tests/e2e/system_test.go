//go:build e2e

package e2e

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/tests/e2e/harness"
)

func TestE4NetworkAndDNS(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("network status")
	harness.Covers("dns status")

	network := e.Machctl("network", "status", "--json")
	if network.Code != 0 {
		t.Fatalf("network status: %+v", network)
	}
	var networkJSON struct {
		Machines []json.RawMessage `json:"machines"`
	}
	if err := json.Unmarshal([]byte(network.Stdout), &networkJSON); err != nil {
		t.Fatalf("network status JSON: %v\n%s", err, network.Stdout)
	}

	dns := e.Machctl("dns", "status")
	if dns.Code != 0 || !strings.Contains(dns.Stdout, "state:") || !strings.Contains(dns.Stdout, "listener:") {
		t.Fatalf("dns status: %+v", dns)
	}
}

func TestE4Config(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("config list")
	harness.Covers("config get")
	harness.Covers("config set")

	listed := e.MustMachctl("config", "list", "--json")
	var config struct {
		Entries []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(listed.Stdout), &config); err != nil {
		t.Fatalf("config list JSON: %v\n%s", err, listed.Stdout)
	}
	if len(config.Entries) == 0 {
		t.Fatal("config list returned no keys")
	}

	for _, entry := range config.Entries {
		entry := entry
		t.Run(entry.Key, func(t *testing.T) {
			got := e.MustMachctl("config", "get", entry.Key, "--json")
			var response struct {
				Entries []struct {
					Key   string `json:"key"`
					Value string `json:"value"`
				} `json:"entries"`
			}
			if err := json.Unmarshal([]byte(got.Stdout), &response); err != nil {
				t.Fatalf("config get JSON: %v\n%s", err, got.Stdout)
			}
			if len(response.Entries) != 1 || response.Entries[0].Key != entry.Key || response.Entries[0].Value != entry.Value {
				t.Fatalf("config get %s: got %+v, want %q=%q", entry.Key, response.Entries, entry.Key, entry.Value)
			}

			set := e.MustMachctl("config", "set", entry.Key, entry.Value)
			if !strings.Contains(set.Stdout, entry.Key+": "+entry.Value) {
				t.Fatalf("config set %s: %q", entry.Key, set.Stdout)
			}
		})
	}

	invalid := e.Machctl("config", "set", "default_cpus", "not-a-number")
	if invalid.Code == 0 || !strings.Contains(invalid.Stderr, "default_cpus") {
		t.Fatalf("invalid config value: %+v", invalid)
	}
}

func TestE4SystemStatusDoctorAndLogs(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("system status")
	harness.Covers("system doctor")
	harness.Covers("system logs")

	status := e.MustMachctl("system", "status")
	if !strings.Contains(status.Stdout, "state:") || !strings.Contains(status.Stdout, "vms:") {
		t.Fatalf("system status: %q", status.Stdout)
	}

	doctor := e.MustMachctl("system", "doctor")
	if !strings.Contains(doctor.Stdout, "CHECK") || !strings.Contains(doctor.Stdout, "controller") {
		t.Fatalf("system doctor: %q", doctor.Stdout)
	}

	events := e.MustMachctl("system", "logs")
	if !strings.Contains(events.Stdout, "controller.started") {
		t.Fatalf("system logs did not include startup event: %q", events.Stdout)
	}

	filtered := e.Machctl("system", "logs", "--file", "controller", "--lines", "5", "--level", "info", "--since", "1h")
	if filtered.Code != 0 {
		t.Fatalf("filtered system logs: %+v", filtered)
	}

	follow := e4RunBounded(t, e, "system", "logs", "--follow")
	if !follow.timedOut || !strings.Contains(follow.stdout, "controller.started") {
		t.Fatalf("bounded system logs follow: %+v", follow)
	}
}

func TestE4SystemBundle(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("system bundle")
	destination := filepath.Join(t.TempDir(), e.Name("bundle")+".tar.gz")

	result := e.MustMachctl("system", "bundle", destination)
	if !strings.Contains(result.Stdout, destination) {
		t.Fatalf("bundle output: %q", result.Stdout)
	}
	names := e4TarNames(t, destination)
	for _, want := range []string{"version.txt", "system-status.json", "system-doctor.json", "network-status.json", "uname.txt"} {
		if !names[want] {
			t.Errorf("bundle missing %s", want)
		}
	}
	for name := range names {
		if strings.Contains(name, "id_ed25519") || strings.HasSuffix(name, ".sock") ||
			strings.HasPrefix(name, "machines/") || strings.HasPrefix(name, "home/") ||
			strings.HasPrefix(name, "ssh/") || strings.HasSuffix(name, ".raw") {
			t.Errorf("bundle included excluded private material %s", name)
		}
	}
}

func TestE4SystemMigrate(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("system migrate")
	result := e.MustMachctl("system", "migrate")
	if !strings.Contains(result.Stdout, "schema:") || !strings.Contains(result.Stdout, "unchanged") {
		t.Fatalf("system migrate in private root: %q", result.Stdout)
	}
	if _, err := os.Stat(filepath.Join(e.Root(), "config.yaml")); err != nil {
		t.Fatalf("private config missing after migrate: %v", err)
	}
}

func TestE4CompletionScripts(t *testing.T) {
	e := harness.Start(t)
	for _, shell := range []string{"bash", "zsh", "fish"} {
		shell := shell
		t.Run(shell, func(t *testing.T) {
			switch shell {
			case "bash":
				harness.Covers("completion bash")
			case "zsh":
				harness.Covers("completion zsh")
			case "fish":
				harness.Covers("completion fish")
			}
			interpreter := harness.LookHost(t, shell)
			script := e.MustMachctl("completion", shell).Stdout
			scriptPath := filepath.Join(t.TempDir(), shell+".completion")
			if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
				t.Fatal(err)
			}

			var result harness.Result
			switch shell {
			case "bash":
				result = e.Host(interpreter, "-c", `source "$1"; machctl __complete vm ""`, "machctl", scriptPath)
			case "zsh":
				result = e.Host(interpreter, "-fc", `autoload -Uz compinit; compinit -i; source "$1"; machctl __complete vm ""`, "machctl", scriptPath)
			case "fish":
				result = e.Host(interpreter, "-c", `source $argv[1]; machctl __complete vm ""`, scriptPath)
			}
			if result.Code != 0 || !strings.Contains(result.Stdout, "create") {
				t.Fatalf("%s completion: %+v", shell, result)
			}
		})
	}
}

func TestE4VersionAndHelp(t *testing.T) {
	e := harness.Start(t)
	harness.Covers("version")

	version := e.MustMachctl("version")
	if !strings.HasPrefix(version.Stdout, "machctl ") || !strings.HasSuffix(version.Stdout, "\n") {
		t.Fatalf("version: %q", version.Stdout)
	}

	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{name: "help", args: []string{"help"}, want: "Usage: machctl"},
		{name: "help-system", args: []string{"help", "system"}, want: "machctl system status"},
		{name: "group-help", args: []string{"system", "--help"}, want: "machctl system logs"},
		{name: "verb-help", args: []string{"system", "status", "--help"}, want: "machctl system status"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := e.MustMachctl(test.args...)
			if !strings.Contains(result.Stdout, test.want) {
				t.Fatalf("%v: %q", test.args, result.Stdout)
			}
		})
	}
}

type e4BoundedResult struct {
	stdout   string
	stderr   string
	code     int
	timedOut bool
}

func e4RunBounded(t *testing.T, e *harness.Env, args ...string) e4BoundedResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	command := exec.CommandContext(ctx, filepath.Join(e.Bin(), "machctl"), args...)
	command.Env = e4Env(e)
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	code := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else {
			code = 1
		}
	}
	return e4BoundedResult{stdout: stdout.String(), stderr: stderr.String(), code: code, timedOut: ctx.Err() == context.DeadlineExceeded}
}

func e4Env(e *harness.Env) []string {
	values := append([]string(nil), os.Environ()...)
	for key, value := range map[string]string{
		"MACH_HOME":     e.Root(),
		"HOME":          e.Home(),
		"DOCKER_CONFIG": filepath.Join(e.Home(), ".docker"),
		"KUBECONFIG":    filepath.Join(e.Home(), ".kube", "config"),
		"GOCOVERDIR":    filepath.Join(e.Root(), "cover"),
		"PATH":          e.Bin() + ":/usr/bin:/bin:/usr/sbin:/sbin",
	} {
		prefix := key + "="
		filtered := values[:0]
		for _, current := range values {
			if !strings.HasPrefix(current, prefix) {
				filtered = append(filtered, current)
			}
		}
		values = append(filtered, prefix+value)
	}
	return values
}

func e4TarNames(t *testing.T, path string) map[string]bool {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer compressed.Close()
	reader := tar.NewReader(compressed)
	names := make(map[string]bool)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names[header.Name] = true
	}
}
