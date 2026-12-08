//go:build darwin

package networkhelper

import (
	"net"

	"golang.org/x/sys/unix"
)

var peerUID = func(fd int) (uint32, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, err
	}
	return cred.Uid, nil
}

func peerUIDConn(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	var callbackErr error
	err = raw.Control(func(fd uintptr) { uid, callbackErr = peerUID(int(fd)) })
	if err != nil {
		return 0, err
	}
	if callbackErr != nil {
		return 0, callbackErr
	}
	return uid, nil
}
