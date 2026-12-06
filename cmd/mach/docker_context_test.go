package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/dockercontext"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestDockerCLIRunnerRecognizesOnlyMissingMachContext(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "docker")
	contents := "#!/bin/sh\necho '[]'\necho 'context \"mach\": context not found: missing metadata' >&2\nexit 1\n"
	if err := os.WriteFile(script, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := (dockerCLIRunner{executable: script}).Run(t.Context(), "context", "inspect", "mach")
	if !errors.Is(err, dockercontext.ErrNotFound) {
		t.Fatalf("missing context error = %v", err)
	}
	_, err = (dockerCLIRunner{executable: script}).Run(t.Context(), "context", "inspect", "other")
	if err == nil || errors.Is(err, dockercontext.ErrNotFound) {
		t.Fatalf("unrelated failure = %v", err)
	}
}

func TestUpdateDockerContextUsesOnlyTaskOwnedDockerCLI(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "docker")
	contents := `#!/bin/sh
printf '%s\n' "$*" >> "$DOCKER_TEST_LOG"
if [ "$1 $2 $3" = "context inspect mach" ]; then
  echo '[]'
  echo 'context "mach": context not found: missing metadata' >&2
  exit 1
fi
exit 0
`
	if err := os.WriteFile(script, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DOCKER_TEST_LOG", log)
	root := filepath.Join(dir, "state")
	if err := updateDockerContext(t.Context(), "docker enable", root, nil, nil); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	text := string(calls)
	if !strings.Contains(text, "context inspect mach") ||
		!strings.Contains(text, "context create mach --description "+dockercontext.Description+" --docker host=unix://"+root+"/run/docker.sock") ||
		strings.Contains(text, "context use") {
		t.Fatalf("unexpected Docker CLI calls: %q", text)
	}
}

func TestUpdateDockerContextRequiresCLIOnlyWhenEnabling(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := updateDockerContext(t.Context(), "docker disable", t.TempDir(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := updateDockerContext(t.Context(), "docker enable", t.TempDir(), nil, nil); status.Code(err) != codes.Unavailable {
		t.Fatalf("enable without Docker CLI = %v", err)
	}
}

func TestDockerLifecycleContextActions(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "docker")
	contents := `#!/bin/sh
printf '%s\n' "$*" >> "$DOCKER_TEST_LOG"
if [ "$1 $2 $3" = "context inspect mach" ]; then
  printf '%s\n' '[{"Name":"mach","Metadata":{"Description":"io.machvm.owner=mach-go-v1"},"Endpoints":{"docker":{"Host":"unix://` + dir + `/state/run/docker.sock"}}}]'
fi
exit 0
`
	if err := os.WriteFile(script, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DOCKER_TEST_LOG", log)
	root := filepath.Join(dir, "state")
	for _, test := range []struct {
		command string
		want    []string
	}{
		{"docker enable", []string{"context inspect mach"}},
		{"docker start", []string{"context inspect mach"}},
		{"docker restart", []string{"context inspect mach"}},
		{"docker stop", nil},
		{"docker disable", []string{"context inspect mach", "context rm mach"}},
	} {
		t.Run(test.command, func(t *testing.T) {
			if err := os.WriteFile(log, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := updateDockerContext(t.Context(), test.command, root, nil, nil); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			got := strings.FieldsFunc(strings.TrimSpace(string(data)), func(r rune) bool { return r == '\n' })
			if strings.Join(got, "|") != strings.Join(test.want, "|") {
				t.Fatalf("calls = %q, want %q", got, test.want)
			}
		})
	}
}
