//go:build !darwin || !arm64

package worker

import (
	"context"
	"errors"
)

func probe() (Capabilities, error) {
	return Capabilities{}, errors.New("the native VM worker requires Apple Silicon macOS")
}

func validateConfiguration(string, uint64, uint64) error {
	_, err := probe()
	return err
}

func bootSmoke(context.Context, string, uint64, uint64, bootOptions) error {
	_, err := probe()
	return err
}

// CloneDisk reports that APFS cloning is unavailable on this platform.
func CloneDisk(string, string) error {
	_, err := probe()
	return err
}
