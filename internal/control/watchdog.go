package control

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

const parentWatchdogEnv = "MACH_PARENT_WATCHDOG_FD"

func environmentWith(key, value string) []string {
	prefix := key + "="
	environment := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, prefix) {
			environment = append(environment, entry)
		}
	}
	return append(environment, prefix+value)
}

// attachParentWatchdog gives a worker a read end whose EOF means its owning
// controller exited. The returned close function is safe to call after Wait.
func attachParentWatchdog(cmd *exec.Cmd) (func() error, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	fd := 3 + len(cmd.ExtraFiles)
	cmd.ExtraFiles = append(cmd.ExtraFiles, read)
	cmd.Env = append(cmd.Env, parentWatchdogEnv+"="+strconv.Itoa(fd))
	return func() error { return errors.Join(read.Close(), write.Close()) }, nil
}
