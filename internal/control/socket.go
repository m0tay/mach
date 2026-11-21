package control

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"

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

func GuestSocketPath(root, id string) string {
	hash := sha256.Sum256([]byte(id))
	return filepath.Join(root, "run", fmt.Sprintf("guest-%x.sock", hash[:8]))
}

func Connect(root string) (*grpc.ClientConn, error) {
	return connectSocket(SocketPath(root))
}

func connectSocket(path string) (*grpc.ClientConn, error) {
	return grpc.NewClient("passthrough:///mach-local",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			dialer := net.Dialer{}
			conn, err := dialer.DialContext(ctx, "unix", path)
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

// ListenGuest opens a same-user-only socket for an isolated worker.
func ListenGuest(root, id string) (net.Listener, error) {
	return listenLocal(GuestSocketPath(root, id))
}

func prepareSocketDirectory(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return err
	}
	owner := info.Sys().(*syscall.Stat_t).Uid
	if !info.IsDir() || owner != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("runtime directory must be owned by the current user and writable only by that user")
	}
	return nil
}

func listenLocal(path string) (net.Listener, error) {
	if err := prepareSocketDirectory(path); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("bind local socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	return localListener{listener}, nil
}
