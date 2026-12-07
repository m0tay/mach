//go:build e2e

package e2e

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/tests/e2e/harness"
)

func TestEngineCommands(t *testing.T) {
	harness.Require(t, harness.Docker)
	harness.Require(t, harness.K3s)
	e := harness.Start(t)
	docker := harness.LookHost(t, "docker")

	var dockerContainer, dockerOnlyImage string
	t.Cleanup(func() {
		if dockerContainer != "" {
			_ = e.Host(docker, "--context", "mach", "rm", "--force", dockerContainer)
			_ = e.Host(docker, "--context", "mach", "image", "rm", "nginx:alpine")
		}
		if dockerOnlyImage != "" {
			_ = e.Host(docker, "--context", "mach", "image", "rm", dockerOnlyImage)
		}
		_ = e.Machctl("docker", "disable")
	})

	t.Run("docker import rejects unsafe sources", func(t *testing.T) {
		harness.Covers("docker import")
		overlap := filepath.Join(e.Root(), "source")
		if err := os.MkdirAll(overlap, 0o700); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name string
			path string
			want string
		}{
			{name: "relative", path: "relative", want: "expected DIR; run 'machctl help docker'"},
			{name: "missing", path: filepath.Join(t.TempDir(), "missing"), want: "inspect import source: lstat"},
			{name: "state overlap", path: overlap, want: "state roots overlap"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				result := e.Machctl("docker", "import", tc.path)
				if result.Code == 0 {
					t.Fatalf("docker import %q unexpectedly succeeded: %+v", tc.path, result)
				}
				if !strings.Contains(result.Stderr, tc.want) {
					t.Fatalf("docker import %q stderr %q does not contain %q", tc.path, result.Stderr, tc.want)
				}
			})
		}
	})

	t.Run("docker lifecycle", func(t *testing.T) {
		harness.Covers("docker enable", "docker disable", "docker start", "docker stop", "docker restart", "docker status", "docker logs")

		if result := e.Machctl("docker", "enable"); result.Code != 0 || !strings.Contains(result.Stdout, "docker: running") {
			t.Fatalf("docker enable: %+v", result)
		}
		if result := e.Machctl("docker", "status"); result.Code != 0 || !e3Field(result.Stdout, "state", "running") {
			t.Fatalf("docker status after enable: %+v", result)
		}
		if result := e.Machctl("docker", "logs", "--lines", "20"); result.Code != 0 {
			t.Fatalf("docker logs: %+v", result)
		}
		if result := e.Machctl("docker", "stop"); result.Code != 0 || !strings.Contains(result.Stdout, "docker: stopped") {
			t.Fatalf("docker stop: %+v", result)
		}
		stopped := e.Machctl("docker", "status")
		if stopped.Code != 0 || (!e3Field(stopped.Stdout, "state", "stopped") && !e3Field(stopped.Stdout, "state", "unavailable")) {
			t.Fatalf("docker status after stop: %+v", stopped)
		}
		if result := e.Machctl("docker", "start"); result.Code != 0 || !strings.Contains(result.Stdout, "docker: running") {
			t.Fatalf("docker start: %+v", result)
		}
		if result := e.Machctl("docker", "restart"); result.Code != 0 || !strings.Contains(result.Stdout, "docker: running") {
			t.Fatalf("docker restart: %+v", result)
		}
		if result := e.Machctl("docker", "disable"); result.Code != 0 || !strings.Contains(result.Stdout, "docker: disabled") {
			t.Fatalf("docker disable: %+v", result)
		}
		if result := e.Machctl("docker", "status"); result.Code != 0 || !e3Field(result.Stdout, "state", "disabled") {
			t.Fatalf("docker status after disable: %+v", result)
		}
		if result := e.Machctl("docker", "enable"); result.Code != 0 || !strings.Contains(result.Stdout, "docker: running") {
			t.Fatalf("restore docker engine: %+v", result)
		}
	})

	t.Run("docker published port", func(t *testing.T) {
		harness.Covers("docker run", "network status")
		dockerContainer = e.Name("nginx")
		run := e.Host(docker, "--context", "mach", "run", "-d", "--name", dockerContainer, "-p", "127.0.0.1:0:80", "nginx:alpine")
		if run.Code != 0 || strings.TrimSpace(run.Stdout) == "" {
			t.Fatalf("docker run: %+v", run)
		}

		portResult := e.Host(docker, "--context", "mach", "port", dockerContainer, "80/tcp")
		if portResult.Code != 0 {
			t.Fatalf("docker port: %+v", portResult)
		}
		port := e3PublishedPort(t, portResult.Stdout)
		client := &http.Client{Timeout: 3 * time.Second}
		e.Eventually(2*time.Minute, func() error {
			response, err := client.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
			if err != nil {
				return err
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				return fmt.Errorf("HTTP status %s", response.Status)
			}
			return nil
		})

		network := e.Machctl("network", "status")
		if network.Code != 0 || !strings.Contains(network.Stdout, strconv.Itoa(port)) || !strings.Contains(network.Stdout, dockerContainer) {
			t.Fatalf("network status: %+v", network)
		}
	})

	t.Run("k8s workload and kubeconfig", func(t *testing.T) {
		harness.Covers("k8s status", "k8s kubeconfig")
		kubectl := harness.LookHost(t, "kubectl")
		if result := e.Machctl("k8s", "status"); result.Code != 0 || !e3Field(result.Stdout, "state", "reachable") {
			t.Fatalf("k8s status: %+v", result)
		}
		config := e.Machctl("k8s", "kubeconfig")
		if config.Code != 0 || !strings.Contains(config.Stdout, "current-context: mach") || !strings.Contains(config.Stdout, "server: https://127.0.0.1:") {
			t.Fatalf("k8s kubeconfig: %+v", config)
		}
		configPath := filepath.Join(e.Home(), ".kube", "config")
		if err := os.WriteFile(configPath, []byte(config.Stdout), 0o600); err != nil {
			t.Fatal(err)
		}

		deployment := e.Name("k8s-deployment")
		service := e.Name("k8s-service")
		e3DeleteObjects := func() {
			_ = e.Host(kubectl, "--context", "mach", "delete", "service", service, "deployment", deployment, "--ignore-not-found", "--wait=true")
		}
		t.Cleanup(e3DeleteObjects)
		created := e.Host(kubectl, "--context", "mach", "create", "deployment", deployment, "--image=nginx:alpine", "--replicas=1")
		if created.Code != 0 || !strings.Contains(created.Stdout, deployment) {
			t.Fatalf("kubectl create deployment: %+v", created)
		}
		ready := e.Host(kubectl, "--context", "mach", "rollout", "status", "deployment/"+deployment, "--timeout=3m")
		if ready.Code != 0 {
			t.Fatalf("kubectl rollout status: %+v", ready)
		}
		exposed := e.Host(kubectl, "--context", "mach", "expose", "deployment", deployment, "--name", service, "--port", "80", "--target-port", "80")
		if exposed.Code != 0 || !strings.Contains(exposed.Stdout, service) {
			t.Fatalf("kubectl expose service: %+v", exposed)
		}
		port := e3FreePort(t)
		sh := harness.LookHost(t, "sh")
		curl := harness.LookHost(t, "curl")
		logPath := filepath.Join(t.TempDir(), "port-forward.log")
		script := `set -eu
"$1" --context mach port-forward --address 127.0.0.1 "$2" "$3:80" >"$4" 2>&1 &
pid=$!
cleanup() { kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; }
trap cleanup EXIT
i=0
while [ "$i" -lt 600 ]; do
  if ! kill -0 "$pid" 2>/dev/null; then
    cat "$4"
    exit 1
  fi
  if "$5" --silent --show-error --fail --max-time 1 "http://127.0.0.1:$3/"; then
    exit 0
  fi
  i=$((i + 1))
done
cat "$4"
exit 1
`
		forwarded := e.Host(sh, "-c", script, "mach-e2e-port-forward", kubectl, "service/"+service, strconv.Itoa(port), logPath, curl)
		if forwarded.Code != 0 {
			t.Fatalf("kubectl port-forward service: %+v", forwarded)
		}
	})

	t.Run("docker and k3s image stores are separate", func(t *testing.T) {
		harness.Covers("k8s status")
		if result := e.Machctl("k8s", "status"); result.Code != 0 || !e3Field(result.Stdout, "state", "reachable") {
			t.Fatalf("k8s status before image-store check: %+v", result)
		}
		dockerOnlyImage = strings.ToLower(e.Name("docker-only")) + ":local"
		tagged := e.Host(docker, "--context", "mach", "tag", "nginx:alpine", dockerOnlyImage)
		if tagged.Code != 0 {
			t.Fatalf("docker tag: %+v", tagged)
		}
		inspect := e.Host(docker, "--context", "mach", "image", "inspect", dockerOnlyImage)
		if inspect.Code != 0 {
			t.Fatalf("docker image inspect: %+v", inspect)
		}
		// k3s ctr talks to K3s's own containerd (/run/k3s/containerd), not the
		// default containerd socket Docker uses.
		images := e.Mach("-m", "mach-system", "-u", "root", "k3s", "ctr", "--namespace", "k8s.io", "images", "list")
		if images.Code != 0 {
			t.Fatalf("k3s containerd image list: %+v", images)
		}
		// The workload subtest pulled nginx through K3s: seeing it proves this
		// is the K3s store before asserting the Docker-only tag is absent.
		if !strings.Contains(images.Stdout, "nginx") {
			t.Fatalf("K3s containerd store does not list the workload's nginx image:\n%s", images.Stdout)
		}
		if strings.Contains(images.Stdout, dockerOnlyImage) {
			t.Fatalf("Docker-only image appeared in K3s containerd: %s", dockerOnlyImage)
		}
	})

	t.Run("dashboard shows live engine objects", func(t *testing.T) {
		harness.Covers("docker status", "k8s status")
		if dockerContainer == "" {
			t.Skip("published-port subtest did not start a container")
		}
		u := e.TUI(160, 30)
		u.WaitFor("· vm", 10*time.Second)
		for view, want := range map[string]string{"containers": "nginx:alpine", "nodes": "Ready"} {
			u.Send(":")
			u.Type(view)
			u.Send("Enter")
			u.WaitFor("· "+view, 10*time.Second)
			u.WaitFor(want, 30*time.Second)
		}
		u.Send(":")
		u.Type("q")
		u.Send("Enter")
	})

	t.Run("apple container read-only commands", func(t *testing.T) {
		harness.Covers("container status", "container doctor")
		if _, err := os.Stat("/usr/local/bin/container"); err != nil {
			t.Skip("Apple container CLI is not installed")
		}
		for _, command := range []string{"status", "doctor"} {
			result := e.Machctl("container", command)
			if result.Code != 0 || !strings.Contains(result.Stdout, "state:") {
				t.Fatalf("container %s: %+v", command, result)
			}
		}
	})
}

func e3PublishedPort(t *testing.T, output string) int {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		_, port, err := net.SplitHostPort(line)
		if err != nil {
			continue
		}
		value, err := strconv.Atoi(port)
		if err == nil && value > 0 && value <= 65535 {
			return value
		}
	}
	t.Fatalf("no published port in %q", output)
	return 0
}

func e3FreePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// e3Field reports whether status output has "key:" followed by value; the
// status renderer pads keys into an aligned column.
func e3Field(output, key, value string) bool {
	for _, line := range strings.Split(output, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == key && strings.TrimSpace(v) == value {
			return true
		}
	}
	return false
}
