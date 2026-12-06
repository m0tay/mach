package control

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/m0tay/mach/internal/logx"
	"golang.org/x/sys/unix"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const maxMessageSize = 4 << 20

func SocketPath(root string) string {
	return filepath.Join(root, "run", "machd.sock")
}

func FDSocketPath(root string) string {
	return filepath.Join(root, "run", "machd-fd.sock")
}

func verifyPeer(conn *net.UnixConn, controller bool) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var peerErr error
	err = raw.Control(func(fd uintptr) {
		uid, err := peerUID(int(fd))
		if err != nil {
			peerErr = err
		} else if !peerAllowed(uid, uint32(os.Geteuid()), controller) {
			peerErr = fmt.Errorf("controller peer UID %d differs from local UID", uid)
		}
	})
	if err != nil {
		return err
	}
	return peerErr
}

func peerAllowed(uid, local uint32, controller bool) bool {
	return uid == local || controller && runtime.GOOS == "darwin" && uid == 0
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
		if verifyPeer(conn, false) == nil {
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
		grpc.WithUnaryInterceptor(logx.UnaryClientInterceptor()),
		grpc.WithStreamInterceptor(logx.StreamClientInterceptor()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			dialer := net.Dialer{}
			conn, err := dialer.DialContext(ctx, "unix", path)
			if err != nil {
				return nil, err
			}
			// launchd creates activated listeners as root, so Darwin clients see
			// UID 0 while the server still verifies each connecting user.
			if err := verifyPeer(conn.(*net.UnixConn), true); err != nil {
				conn.Close()
				return nil, err
			}
			return conn, nil
		}),
		grpc.WithInitialWindowSize(streamWindow), grpc.WithInitialConnWindowSize(2*streamWindow),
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
	// Serialize inspection and bind for staged listeners sharing this directory.
	fd, err := unix.Open(filepath.Join(filepath.Dir(path), ".bind.lock"),
		unix.O_CREAT|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open bind lock: %w", err)
	}
	defer unix.Close(fd)
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		return nil, fmt.Errorf("acquire bind lock: %w", err)
	}
	if err := removeStaleSocket(path); err != nil {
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

// Only a refused connection proves a bound pathname no longer has a listener.
func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("refuse to replace non-socket or foreign-owned path %s", path)
	}
	conn, err := net.DialTimeout("unix", path, 250*time.Millisecond)
	if err == nil {
		conn.Close()
		return fmt.Errorf("local listener is already active at %s", path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("probe existing socket: %w", err)
	}
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return fmt.Errorf("socket changed during inspection: %s", path)
	}
	return os.Remove(path)
}
