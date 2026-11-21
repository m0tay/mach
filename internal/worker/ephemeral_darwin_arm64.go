package worker

import "golang.org/x/sys/unix"

func cloneDisk(source, target string) error {
	return unix.Clonefile(source, target, unix.CLONE_NOFOLLOW|unix.CLONE_NOOWNERCOPY)
}
