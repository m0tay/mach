package worker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func prepareEFIVariables(disk string, persistent bool) (string, bool, func(), error) {
	source := filepath.Join(filepath.Dir(disk), "efi_vars.bin")
	info, err := os.Lstat(source)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, nil, fmt.Errorf("inspect EFI variable store: %w", err)
	}
	exists := err == nil
	if exists && (!info.Mode().IsRegular() || info.Size() == 0) {
		return "", false, nil, errors.New("EFI variable store must be a nonempty regular file")
	}
	if persistent {
		return source, exists, func() {}, nil
	}

	directory, err := os.MkdirTemp("", "mach-efi-*")
	if err != nil {
		return "", false, nil, fmt.Errorf("create disposable EFI variable directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	target := filepath.Join(directory, "efi_vars.bin")
	if exists {
		data, err := os.ReadFile(source)
		if err == nil {
			err = os.WriteFile(target, data, 0o600)
		}
		if err != nil {
			cleanup()
			return "", false, nil, fmt.Errorf("copy EFI variable store: %w", err)
		}
	}
	return target, exists, cleanup, nil
}
