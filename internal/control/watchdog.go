package control

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
)

const parentWatchdogEnv = "MACH_PARENT_WATCHDOG_FD"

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
