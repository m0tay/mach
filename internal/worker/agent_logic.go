package worker

import (
	"errors"
	"os"
	"path/filepath"
)

func finishAgentWait(err error, retryIdentityMismatch bool) bool {
	return err == nil || (errors.Is(err, errUnexpectedAgentIdentity) && !retryIdentityMismatch)
}

func recordCloneCapability(directory string) error {
	temporary, err := os.CreateTemp(directory, ".clone-capability-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(0o600); err == nil {
		_, err = temporary.WriteString(cloneCapability)
	}
	if err == nil {
		err = temporary.Sync()
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(directory, cloneCapabilityFile))
}
