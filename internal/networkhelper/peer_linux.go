//go:build linux

package networkhelper

import (
	"net"

	"golang.org/x/sys/unix"
)

var peerUID = func(fd int) (uint32, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return uint32(cred.Uid), nil
}

func peerUIDConn(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	var callbackErr error
	if err := raw.Control(func(fd uintptr) { uid, callbackErr = peerUID(int(fd)) }); err != nil {
		return 0, err
	}
	return uid, callbackErr
}
