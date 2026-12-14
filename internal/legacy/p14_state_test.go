package legacy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestP14LegacyStateInventoryBranches(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "machines"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plain", "missing"} {
		if err := os.WriteFile(filepath.Join(root, "machines", name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "machines", "badjson"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "machines", "badjson", "machine.yaml"), []byte("["), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, err := Load(root); err != nil || len(state.Broken) != 1 || state.Broken[0].Name != "badjson" {
		t.Fatalf("bad descriptor must be reported as broken: %+v, %v", state, err)
	} else if _, ok := state.FindBroken("BADJSON"); !ok {
		t.Fatal("FindBroken is case-insensitive")
	}

	root = t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "machines"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err != nil {
		t.Fatal(err)
	}
	if _, err := configuredPath(root, filepath.Join(root, "missing", "child"), "data_dir"); err != nil {
		t.Fatal(err)
	}
	if _, err := configuredPath(root, filepath.Join(root, ".."), "data_dir"); !errors.Is(err, ErrConfigPathOutsideRoot) {
		t.Fatalf("outside err=%v", err)
	}
}
