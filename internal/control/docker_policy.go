package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const dockerPolicySchema = 1

type dockerPolicy struct {
	Schema    int    `json:"schema"`
	Enabled   bool   `json:"enabled"`
	MachineID string `json:"machine_id"`
	Name      string `json:"name"`
}

func dockerPolicyPath(root string) string {
	return filepath.Join(root, "engines", "docker.json")
}

func readDockerPolicy(root string) (dockerPolicy, bool, error) {
	data, mode, err := readRegular(dockerPolicyPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return dockerPolicy{}, false, nil
	}
	if err != nil {
		return dockerPolicy{}, false, err
	}
	if mode.Perm()&0o077 != 0 {
		return dockerPolicy{}, false, errors.New("Docker policy must not be accessible to other users")
	}
	var policy dockerPolicy
	if err := json.Unmarshal(data, &policy); err != nil {
		return dockerPolicy{}, false, fmt.Errorf("parse Docker policy: %w", err)
	}
	if policy.Schema != dockerPolicySchema || policy.MachineID == "" || policy.Name == "" {
		return dockerPolicy{}, false, errors.New("Docker policy is incomplete or uses an unsupported schema")
	}
	return policy, true, nil
}

func writeDockerPolicy(root string, policy dockerPolicy) error {
	policy.Schema = dockerPolicySchema
	if policy.MachineID == "" || policy.Name == "" {
		return errors.New("Docker policy requires a machine identity")
	}
	directory := filepath.Dir(dockerPolicyPath(root))
	if info, err := os.Lstat(directory); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("Docker policy directory must be a real directory")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(directory, 0o700); err != nil {
			return err
		}
	} else {
		return err
	}
	data, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(dockerPolicyPath(root), append(data, '\n'), 0o600)
}
