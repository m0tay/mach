package worker

import (
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"

	"github.com/ebitengine/purego"
)

// attachConsole wires a Virtio console port to a bounded log file. The guest
// writes into a pipe that Go drains, so the size limit holds. The returned
// cleanup must run after the VM is gone.
func attachConsole(native objcRuntime, config objcID, path string) (func(), error) {
	if err := rotateConsoleLog(path); err != nil {
		return nil, fmt.Errorf("rotate console log: %w", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create console log: %w", err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		file.Close()
		return nil, err
	}
	var done sync.WaitGroup
	done.Add(1)
	go func() {
		defer done.Done()
		_, _ = io.Copy(&boundedLog{w: file, limit: consoleLogLimit}, reader)
	}()
	cleanup := func() {
		_ = writer.Close()
		done.Wait()
		_ = reader.Close()
		_ = file.Close()
	}

	var send func(objcID, objcSelector) objcID
	var release func(objcID, objcSelector)
	var setObject func(objcID, objcSelector, objcID)
	var fromObject func(objcID, objcSelector, objcID) objcID
	var newHandle func(objcID, objcSelector, int32, bool) objcID
	var newAttachment func(objcID, objcSelector, objcID, objcID) objcID
	purego.RegisterFunc(&send, native.address)
	purego.RegisterFunc(&release, native.address)
	purego.RegisterFunc(&setObject, native.address)
	purego.RegisterFunc(&fromObject, native.address)
	purego.RegisterFunc(&newHandle, native.address)
	purego.RegisterFunc(&newAttachment, native.address)
	sel := native.selector

	handle := newHandle(send(objcID(native.getClass("NSFileHandle")), sel("alloc")), sel("initWithFileDescriptor:closeOnDealloc:"), int32(writer.Fd()), false)
	if handle == 0 {
		cleanup()
		return nil, fmt.Errorf("create console file handle")
	}
	defer release(handle, sel("release"))
	attachment := newAttachment(send(objcID(native.getClass("VZFileHandleSerialPortAttachment")), sel("alloc")),
		sel("initWithFileHandleForReading:fileHandleForWriting:"), 0, handle)
	if attachment == 0 {
		cleanup()
		return nil, fmt.Errorf("create console attachment")
	}
	defer release(attachment, sel("release"))
	port := send(objcID(native.getClass("VZVirtioConsoleDeviceSerialPortConfiguration")), sel("new"))
	if port == 0 {
		cleanup()
		return nil, fmt.Errorf("create console port")
	}
	defer release(port, sel("release"))
	setObject(port, sel("setAttachment:"), attachment)
	setObject(config, sel("setSerialPorts:"), fromObject(objcID(native.getClass("NSArray")), sel("arrayWithObject:"), port))
	return cleanup, nil
}
