package guest

import (
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"time"

	"github.com/creack/pty"
	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func terminalSize(rows, columns uint32) (*pty.Winsize, error) {
	if rows == 0 || columns == 0 || rows > math.MaxUint16 || columns > math.MaxUint16 {
		return nil, status.Error(codes.InvalidArgument, "terminal dimensions must be between 1 and 65535")
	}
	return &pty.Winsize{Rows: uint16(rows), Cols: uint16(columns)}, nil
}

func startTerminal(cmd *exec.Cmd, start *api.ExecStart, output io.Writer) (*os.File, func() error, error) {
	size, err := terminalSize(start.GetRows(), start.GetColumns())
	if err != nil {
		return nil, nil, err
	}
	master, slave, err := pty.Open()
	if err != nil {
		return nil, nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	defer master.Close()
	defer slave.Close()

	if err := pty.Setsize(master, size); err != nil {
		return nil, nil, status.Error(codes.FailedPrecondition, err.Error())
	}

	// A fresh nonblocking descriptor lets Go interrupt I/O and set deadlines
	// while the child owns the blocking slave side.
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, nil, status.Error(codes.Internal, err.Error())
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, nil, status.Error(codes.Internal, err.Error())
	}
	terminal := os.NewFile(uintptr(fd), master.Name())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr.Setpgid = false
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	if err := cmd.Start(); err != nil {
		terminal.Close()
		return nil, nil, status.Error(codes.FailedPrecondition, err.Error())
	}

	drained := make(chan error, 1)
	go func() {
		_, err := io.Copy(output, terminal)
		if errors.Is(err, unix.EIO) {
			err = nil // Linux PTYs report EIO after closing the slave.
		}
		drained <- err
	}()
	return terminal, func() error {
		waitErr := cmd.Wait()
		terminal.SetReadDeadline(time.Now().Add(cmd.WaitDelay))
		if err := <-drained; err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
		return waitErr
	}, nil
}

func resizeTerminal(terminal *os.File, rows, columns uint32) error {
	size, err := terminalSize(rows, columns)
	if err != nil {
		return err
	}
	raw, err := terminal.SyscallConn()
	if err == nil {
		var resizeErr error
		controlErr := raw.Control(func(fd uintptr) {
			resizeErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ,
				&unix.Winsize{Row: size.Rows, Col: size.Cols})
		})
		err = errors.Join(controlErr, resizeErr)
	}
	if err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, unix.EIO) {
		return status.Error(codes.Internal, err.Error())
	}
	return nil
}

func sendTerminalEOF(terminal *os.File) error {
	// SyscallConn preserves the Go poller's nonblocking mode.
	raw, err := terminal.SyscallConn()
	if err != nil {
		return nil
	}
	var eof byte
	raw.Control(func(fd uintptr) {
		attributes, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
		if err == nil && attributes.Lflag&unix.ICANON != 0 {
			eof = attributes.Cc[unix.VEOF]
		}
	})
	if eof != 0 {
		_, err = terminal.Write([]byte{eof})
		if err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, unix.EIO) {
			return status.Error(codes.Internal, err.Error())
		}
	}
	return nil
}
