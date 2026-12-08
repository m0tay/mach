//go:build !darwin && !linux

package networkhelper

import (
	"errors"
	"net"
)

var peerUID = func(int) (uint32, error) { return 0, errors.New("peer credentials unsupported") }

func peerUIDConn(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	return uid, raw.Control(func(fd uintptr) { uid, _ = peerUID(int(fd)) })
}
