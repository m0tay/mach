package control

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const maxMessageSize = 4 << 20

func SocketPath(root string) string {
	return filepath.Join(root, "run", "machd.sock")
}

func verifyPeer(conn *net.UnixConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var peerErr error
	err = raw.Control(func(fd uintptr) {
		uid, err := peerUID(int(fd))
		if err != nil {
			peerErr = err
		} else if uid != uint32(os.Geteuid()) {
			peerErr = fmt.Errorf("controller peer UID %d differs from local UID", uid)
		}
	})
	if err != nil {
		return err
	}
	return peerErr
}

type localListener struct {
	*net.UnixListener
}

func (l localListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if verifyPeer(conn) == nil {
			return conn, nil
		}
		conn.Close()
	}
}

func Connect(root string) (*grpc.ClientConn, error) {
	return grpc.NewClient("passthrough:///machd",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			dialer := net.Dialer{}
			conn, err := dialer.DialContext(ctx, "unix", SocketPath(root))
			if err != nil {
				return nil, err
			}
			if err := verifyPeer(conn.(*net.UnixConn)); err != nil {
				conn.Close()
				return nil, err
			}
			return conn, nil
		}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxMessageSize), grpc.MaxCallSendMsgSize(maxMessageSize)))
}
