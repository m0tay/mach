package worker

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundedLogStopsAtLimit(t *testing.T) {
	var out bytes.Buffer
	log := &boundedLog{w: &out, limit: 10}
	for _, chunk := range []string{"12345", "6789012345", "more"} {
		if n, err := log.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatalf("Write(%q) = %d, %v; must report full consumption", chunk, n, err)
		}
	}
	if got, want := out.String(), "1234567890"+consoleTruncated; got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

func TestRotateConsoleLogKeepsPreviousBoot(t *testing.T) {
	path := filepath.Join(t.TempDir(), ConsoleLogName)
	if err := rotateConsoleLog(path); err != nil {
		t.Fatalf("rotate with no log: %v", err)
	}
	for _, boot := range []string{"first", "second"} {
		if err := rotateConsoleLog(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(boot), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	previous, err := os.ReadFile(path + ".1")
	if err != nil || string(previous) != "first" {
		t.Fatalf("previous = %q, %v", previous, err)
	}
}

func TestTailLinesAndFailureContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), ConsoleLogName)
	var lines []string
	for i := range 100 {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tail := tailLines(path, 3)
	if tail != "line 97\nline 98\nline 99" {
		t.Fatalf("tail = %q", tail)
	}
	err := withConsoleTail(fmt.Errorf("no agent"), path)
	if !strings.Contains(err.Error(), "no agent") || !strings.Contains(err.Error(), "line 99") || strings.Contains(err.Error(), "line 50\n") {
		t.Fatalf("error = %v", err)
	}
	if got := withConsoleTail(fmt.Errorf("x"), filepath.Join(t.TempDir(), "missing")); got.Error() != "x" {
		t.Fatalf("missing log changed error: %v", got)
	}
}
