package control

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func openWorkerLease(path string, flags int) (*os.File, error) {
	fd, err := unix.Open(path, flags|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid())) {
		err = errors.New("worker lease must be a regular file owned by the current user")
	}
	if err == nil {
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func lockPersistentWorker(root, id string) (*os.File, error) {
	path := GuestSocketPath(root, id) + ".lease"
	if err := prepareSocketDirectory(path); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "prepare worker lease directory: %v", err)
	}
	lease, err := openWorkerLease(path, unix.O_CREAT)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, status.Error(codes.Aborted, "a worker still holds the VM disk lease")
	}
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "lock VM disk: %v", err)
	}
	return lease, nil
}

// waitPersistentWorkerLease waits up to a minute for an orphaned worker to release the lease.
func waitPersistentWorkerLease(ctx context.Context, root, id string) (*os.File, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		lease, err := lockPersistentWorker(root, id)
		if status.Code(err) != codes.Aborted {
			return lease, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-ticker.C:
		}
	}
}
