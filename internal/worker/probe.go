// Package worker defines the controller's isolated native worker commands.
package worker

import (
	"encoding/json"
	"io"
)

type Capabilities struct {
	MinimumCPUs        uint64 `json:"minimum_cpus"`
	MaximumCPUs        uint64 `json:"maximum_cpus"`
	MinimumMemoryBytes uint64 `json:"minimum_memory_bytes"`
	MaximumMemoryBytes uint64 `json:"maximum_memory_bytes"`
}

// WriteCapabilities is used only inside the native worker subprocess.
func WriteCapabilities(out io.Writer) error {
	capabilities, err := probe()
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(capabilities)
}
