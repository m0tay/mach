package worker

import "golang.org/x/sys/unix"

// CloneDisk creates an independent APFS clone of a raw disk.
func CloneDisk(source, target string) error {
	return unix.Clonefile(source, target, unix.CLONE_NOFOLLOW|unix.CLONE_NOOWNERCOPY)
}
