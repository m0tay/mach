package main

import (
	"net"

	"golang.org/x/sys/unix"
)

// hostMemoryBytes returns the physical memory of the host, or 0.
func hostMemoryBytes() uint64 {
	value, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return value
}

// freeBytes returns the space available to this user on path's volume.
func freeBytes(path string) (uint64, bool) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, false
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), true
}

// peerPID returns the pid of the process listening on a unix socket.
func peerPID(socket string) uint32 {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return 0
	}
	defer conn.Close()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0
	}
	var pid int
	if raw.Control(func(fd uintptr) {
		pid, _ = unix.GetsockoptInt(int(fd), 0 /* SOL_LOCAL */, 2 /* LOCAL_PEERPID */)
	}) != nil || pid < 0 {
		return 0
	}
	return uint32(pid)
}
