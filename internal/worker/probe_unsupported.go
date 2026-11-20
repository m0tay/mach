//go:build !darwin || !arm64

package worker

import "errors"

func probe() (Capabilities, error) {
	return Capabilities{}, errors.New("the native VM worker requires Apple Silicon macOS")
}

func validateConfiguration(string, uint64, uint64) error {
	_, err := probe()
	return err
}
