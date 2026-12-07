package control

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	launchActivateSocket = func(name string, descriptors **int32, count *uintptr) int32 {
		var activate func(string, **int32, *uintptr) int32
		purego.RegisterLibFunc(&activate, purego.RTLD_DEFAULT, "launch_activate_socket")
		return activate(name, descriptors, count)
	}
	launchFree = func(pointer unsafe.Pointer) {
		var free func(unsafe.Pointer)
		purego.RegisterLibFunc(&free, purego.RTLD_DEFAULT, "free")
		free(pointer)
	}
)

func activatedListener(path string) (net.Listener, error) {
	var descriptors *int32
	var count uintptr
	if code := launchActivateSocket("Control", &descriptors, &count); code != 0 {
		err := syscall.Errno(code)
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ESRCH) {
			return nil, nil
		}
		return nil, fmt.Errorf("activate launchd control socket: %w", err)
	}
	defer launchFree(unsafe.Pointer(descriptors))
	if count != 1 || descriptors == nil {
		if descriptors != nil && count <= 1024 {
			for _, fd := range unsafe.Slice(descriptors, count) {
				syscall.Close(int(fd))
			}
		}
		return nil, errors.New("launchd must provide exactly one control socket")
	}
	fd := int(*descriptors)
	syscall.CloseOnExec(fd)
	file := os.NewFile(uintptr(fd), "launchd-control")
	if file == nil {
		syscall.Close(fd)
		return nil, errors.New("invalid launchd control descriptor")
	}
	defer file.Close()
	listener, err := net.FileListener(file)
	runtime.KeepAlive(file)
	if err != nil {
		return nil, err
	}
	unix, ok := listener.(*net.UnixListener)
	if ok {
		unix.SetUnlinkOnClose(false)
	}
	if !ok {
		listener.Close()
		return nil, errors.New("launchd provided a non-Unix control socket")
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		unix.Close()
		return nil, errors.New("launchd control socket must have mode 0600")
	}
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		unix.Close()
		return nil, errors.New("launchd control socket must be owned by the current user")
	}
	return localListener{unix}, nil
}
