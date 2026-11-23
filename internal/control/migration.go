package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
)

const backupPrefix = "metadata-backup-"

var errMigrationConflict = errors.New("metadata migration conflict")

func blockMigrationRollback(root, reason string) error {
	if reason == "" || strings.ContainsRune(reason, '\x00') {
		return errors.New("rollback block reason must be non-empty text")
	}
	if !strings.HasSuffix(reason, "\n") {
		reason += "\n"
	}
	return atomicWrite(filepath.Join(root, "migration-rollback-blocked"), []byte(reason), 0o600)
}

type migrationResult struct {
	schema  uint32
	backup  string
	changed bool
}

type backupManifest struct {
	Source       string   `json:"source"`
	OriginalMode uint32   `json:"original_mode"`
	OriginalHash [32]byte `json:"original_sha256"`
	MigratedHash [32]byte `json:"migrated_sha256"`
}

func migrateMetadata(root string, rollback bool) (migrationResult, error) {
	path := filepath.Join(root, "config.yaml")
	original, mode, err := readRegular(path)
	hasYAML := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return migrationResult{}, err
	}
	data := original
	source := "config.yaml"
	if !hasYAML {
		source = "config.json"
		data, _, err = readRegular(filepath.Join(root, "config.json"))
		if errors.Is(err, fs.ErrNotExist) {
			source = ""
		} else if err != nil {
			return migrationResult{}, err
		}
	}

	document, err := decodeConfig(data)
	if err != nil {
		return migrationResult{}, err
	}
	mapping := document.Content[0]
	schema := uint32(1)
	if node := configValue(mapping, "schema_version"); node != nil {
		if err := node.Decode(&schema); err != nil || (schema != 1 && schema != 2) {
			return migrationResult{}, fmt.Errorf("%w: unsupported schema_version", errMigrationConflict)
		}
	}
	if schema == 2 && !hasYAML {
		return migrationResult{}, fmt.Errorf("%w: schema 2 requires config.yaml", errMigrationConflict)
	}

	if rollback && schema == 1 || !rollback && schema == 2 {
		return migrationResult{schema: schema}, nil
	}
	state, err := legacy.Load(root)
	if err != nil {
		return migrationResult{}, err
	}
	if err := checkQuiescent(state); err != nil {
		return migrationResult{}, err
	}
	if rollback {
		return rollbackConfig(root, path, original, configValue(mapping, "migration_backup"))
	}
	if configValue(mapping, "migration_backup") != nil {
		return migrationResult{}, fmt.Errorf("%w: legacy configuration already contains migration_backup", errMigrationConflict)
	}

	backup, err := os.MkdirTemp(root, backupPrefix+time.Now().UTC().Format("20060102T150405.000000000Z")+"-")
	if err != nil {
		return migrationResult{}, err
	}
	setConfigValue(mapping, "schema_version", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "2"})
	setConfigValue(mapping, "migration_backup", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: filepath.Base(backup)})
	migrated, err := yaml.Marshal(document)
	if err != nil {
		return migrationResult{}, err
	}

	manifest := backupManifest{
		Source: source, OriginalMode: uint32(mode.Perm()),
		OriginalHash: sha256.Sum256(data), MigratedHash: sha256.Sum256(migrated),
	}
	if source != "" {
		if err := atomicWrite(filepath.Join(backup, source), data, 0o600); err != nil {
			return migrationResult{}, err
		}
	}
	if !hasYAML {
		mode = 0o600
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		return migrationResult{}, err
	}
	if err := atomicWrite(filepath.Join(backup, "manifest.json"), manifestData, 0o600); err != nil {
		return migrationResult{}, err
	}
	if err := syncDir(root); err != nil {
		return migrationResult{}, err
	}
	current, _, err := readRegular(path)
	if hasYAML && (err != nil || !bytes.Equal(current, original)) ||
		!hasYAML && !errors.Is(err, fs.ErrNotExist) {
		return migrationResult{}, fmt.Errorf("%w: configuration changed during migration", errMigrationConflict)
	}
	if err := atomicWrite(path, migrated, mode.Perm()); err != nil {
		return migrationResult{}, err
	}
	return migrationResult{schema: 2, backup: backup, changed: true}, nil
}

func rollbackConfig(root, path string, current []byte, pointer *yaml.Node) (migrationResult, error) {
	if _, err := os.Lstat(filepath.Join(root, "migration-rollback-blocked")); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return migrationResult{}, err
		}
		return migrationResult{}, fmt.Errorf("%w: a Go-only disk mutation prevents rollback", errMigrationConflict)
	}
	if pointer == nil || pointer.Tag != "!!str" || !strings.HasPrefix(pointer.Value, backupPrefix) ||
		filepath.Base(pointer.Value) != pointer.Value {
		return migrationResult{}, fmt.Errorf("%w: invalid migration backup reference", errMigrationConflict)
	}
	backup := filepath.Join(root, pointer.Value)
	info, err := os.Lstat(backup)
	if err != nil || !info.IsDir() {
		return migrationResult{}, fmt.Errorf("%w: missing or invalid migration backup", errMigrationConflict)
	}
	data, _, err := readRegular(filepath.Join(backup, "manifest.json"))
	if err != nil {
		return migrationResult{}, err
	}
	var manifest backupManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return migrationResult{}, fmt.Errorf("read backup manifest: %w", err)
	}
	if sha256.Sum256(current) != manifest.MigratedHash {
		return migrationResult{}, fmt.Errorf("%w: migrated configuration has changed", errMigrationConflict)
	}
	var original []byte
	switch manifest.Source {
	case "config.yaml", "config.json":
		original, _, err = readRegular(filepath.Join(backup, manifest.Source))
		if err != nil {
			return migrationResult{}, err
		}
	case "":
	default:
		return migrationResult{}, fmt.Errorf("%w: invalid original configuration source", errMigrationConflict)
	}
	if sha256.Sum256(original) != manifest.OriginalHash || manifest.OriginalMode > 0o777 {
		return migrationResult{}, fmt.Errorf("%w: original configuration backup is damaged", errMigrationConflict)
	}
	if manifest.Source != "config.yaml" {
		fallback, _, err := readRegular(filepath.Join(root, "config.json"))
		if manifest.Source == "" && !errors.Is(err, fs.ErrNotExist) ||
			manifest.Source == "config.json" && (err != nil || !bytes.Equal(fallback, original)) {
			return migrationResult{}, fmt.Errorf("%w: legacy JSON configuration has changed", errMigrationConflict)
		}
	}
	latest, _, err := readRegular(path)
	if err != nil || !bytes.Equal(latest, current) {
		return migrationResult{}, fmt.Errorf("%w: configuration changed during rollback", errMigrationConflict)
	}
	if manifest.Source == "config.yaml" {
		if err := atomicWrite(path, original, fs.FileMode(manifest.OriginalMode)); err != nil {
			return migrationResult{}, err
		}
	} else {
		if err := os.Remove(path); err != nil {
			return migrationResult{}, err
		}
		if err := syncDir(root); err != nil {
			return migrationResult{}, err
		}
	}
	return migrationResult{schema: 1, backup: backup, changed: true}, nil
}

func checkQuiescent(state legacy.State) error {
	paths := []string{
		filepath.Join(state.Config.DataDir, "run", "menu.pid"),
		filepath.Join(state.Config.DataDir, "run", "daemon.pid"),
	}
	for _, machine := range state.Machines {
		paths = append(paths, filepath.Join(machine.Directory, "pid"))
		if err := checkPID(machine.PID, machine.Directory); err != nil {
			return err
		}
	}
	for _, path := range paths {
		data, _, err := readRegular(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		pid, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 31)
		if err != nil || pid == 0 {
			return fmt.Errorf("%w: invalid PID file %s", errMigrationConflict, path)
		}
		if err := checkPID(uint32(pid), path); err != nil {
			return err
		}
	}
	return nil
}

func checkPID(pid uint32, path string) error {
	if pid == 0 {
		return nil
	}
	if pid > 1<<31-1 {
		return fmt.Errorf("%w: invalid PID in %s", errMigrationConflict, path)
	}
	err := syscall.Kill(int(pid), 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return fmt.Errorf("%w: PID %d from %s is active", errMigrationConflict, pid, path)
	}
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func decodeConfig(data []byte) (*yaml.Node, error) {
	var document yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	err := decoder.Decode(&document)
	if errors.Is(err, io.EOF) {
		document = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	} else if err != nil {
		return nil, fmt.Errorf("parse configuration: %w", err)
	} else if err := decoder.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("configuration must contain a single YAML document")
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("configuration must be a mapping")
	}
	// Validate duplicate keys and aliases before editing the syntax tree.
	var keys map[string]yaml.Node
	if err := document.Decode(&keys); err != nil {
		return nil, fmt.Errorf("parse configuration: %w", err)
	}
	return &document, nil
}

func configValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func setConfigValue(mapping *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = value
			return
		}
	}
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

func readRegular(path string) ([]byte, fs.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%w: %s must be a regular file", errMigrationConflict, path)
	}
	data, err := os.ReadFile(path)
	return data, info.Mode(), err
}

func atomicWrite(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".migration-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Chmod(mode); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
