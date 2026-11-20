package control

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/m0tay/mach/internal/legacy"
)

func TestMetadataMigrationRoundTrip(t *testing.T) {
	for _, source := range []string{"config.yaml", "config.json", ""} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			yamlPath := filepath.Join(root, "config.yaml")
			var original []byte
			var originalMode os.FileMode
			if source != "" {
				var err error
				original, err = os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "rust-v0.15.0", "config.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				if source == "config.json" {
					original = []byte(`{"default_machine":"baseline-user","unknown":{"one":true}}`)
				}
				path := filepath.Join(root, source)
				writeMigrationFixture(t, path, original)
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				originalMode = info.Mode().Perm()
			}
			system := filepath.Join(root, "machines", "mach-system")
			if err := os.MkdirAll(system, 0o700); err != nil {
				t.Fatal(err)
			}
			descriptor, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "rust-v0.15.0", "machine.json"))
			if err != nil {
				t.Fatal(err)
			}
			writeMigrationFixture(t, filepath.Join(system, "machine.json"), descriptor)
			writeMigrationFixture(t, filepath.Join(system, "disk.raw"), []byte("fixture disk"))

			result, err := migrateMetadata(root, false)
			if err != nil || !result.changed || result.schema != 2 {
				t.Fatalf("migrate: %+v, %v", result, err)
			}
			migrated, _, err := readRegular(yamlPath)
			if err != nil || !bytes.Contains(migrated, []byte("schema_version: 2")) {
				t.Fatalf("schema version missing: %q, %v", migrated, err)
			}
			if source != "" {
				saved, _, err := readRegular(filepath.Join(result.backup, source))
				if err != nil || !bytes.Equal(saved, original) {
					t.Fatalf("bad backup: %q, %v", saved, err)
				}
				state, err := legacy.Load(root)
				if err != nil || state.Config.DefaultMachine != "baseline-user" || !state.Machines[0].IsSystem() {
					t.Fatalf("bad migrated inventory: %+v, %v", state, err)
				}
			}
			if again, err := migrateMetadata(root, false); err != nil || again.changed {
				t.Fatalf("retry: %+v, %v", again, err)
			}

			restored, err := migrateMetadata(root, true)
			if err != nil || !restored.changed || restored.schema != 1 || restored.backup != result.backup {
				t.Fatalf("rollback: %+v, %v", restored, err)
			}
			if source != "config.yaml" {
				if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
					t.Fatalf("rollback should remove generated YAML: %v", err)
				}
			}
			if source != "" {
				got, mode, err := readRegular(filepath.Join(root, source))
				if err != nil || !bytes.Equal(got, original) || mode.Perm() != originalMode {
					t.Fatalf("rollback did not restore exact configuration and mode: %q %v %v", got, mode, err)
				}
			}
			if again, err := migrateMetadata(root, true); err != nil || again.changed {
				t.Fatalf("rollback retry: %+v, %v", again, err)
			}
			for path, want := range map[string][]byte{"machine.json": descriptor, "disk.raw": []byte("fixture disk")} {
				got, _, err := readRegular(filepath.Join(system, path))
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("migration changed %s: %v", path, err)
				}
			}
		})
	}
}

func TestMigrationGuards(t *testing.T) {
	t.Run("active runtime", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "run"), 0o700); err != nil {
			t.Fatal(err)
		}
		writeMigrationFixture(t, filepath.Join(root, "run", "daemon.pid"), []byte(fmt.Sprint(os.Getpid())))
		if _, err := migrateMetadata(root, false); !errors.Is(err, errMigrationConflict) {
			t.Fatalf("expected active Rust process conflict, got %v", err)
		}
	})
	for _, guard := range []string{"migration-rollback-blocked", "config.yaml", "config.json", "backup"} {
		t.Run(guard, func(t *testing.T) {
			root := t.TempDir()
			if guard == "backup" {
				writeMigrationFixture(t, filepath.Join(root, "config.yaml"), []byte("default_machine: test\n"))
			}
			result, err := migrateMetadata(root, false)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, guard)
			if guard == "backup" {
				path = filepath.Join(result.backup, "config.yaml")
			}
			if guard == "config.yaml" {
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, writeErr := f.WriteString("# changed\n")
				closeErr := f.Close()
				if err := errors.Join(writeErr, closeErr); err != nil {
					t.Fatal(err)
				}
			} else {
				writeMigrationFixture(t, path, []byte("{}\n"))
			}
			if _, err := migrateMetadata(root, true); !errors.Is(err, errMigrationConflict) {
				t.Fatalf("expected rollback conflict, got %v", err)
			}
		})
	}
}

func writeMigrationFixture(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o640); err != nil {
		t.Fatal(err)
	}
}
