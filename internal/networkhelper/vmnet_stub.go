//go:build !darwin || !arm64

package networkhelper

import "errors"

// Start is unavailable away from the supported macOS Apple Silicon host.
func Start(Network) (Iface, error) { return nil, errors.New("vmnet helper requires darwin/arm64") }
