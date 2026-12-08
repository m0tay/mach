//go:build darwin && arm64

package worker

import (
	"errors"
	"fmt"

	"github.com/ebitengine/purego"
)

func attachNetwork(native objcRuntime, config objcID, network *FileHandleNetwork) (func(), error) {
	if network == nil || network.fd == nil {
		return nil, errors.New("network attachment is missing")
	}
	var send func(objcID, objcSelector) objcID
	var release func(objcID, objcSelector)
	var responds func(objcID, objcSelector, objcSelector) bool
	var setObject func(objcID, objcSelector, objcID)
	var setNumber func(objcID, objcSelector, uint64)
	var newHandle func(objcID, objcSelector, int32, bool) objcID
	var newAttachment func(objcID, objcSelector, objcID) objcID
	var fromCString func(objcID, objcSelector, string) objcID
	var fromObject func(objcID, objcSelector, objcID) objcID
	purego.RegisterFunc(&send, native.address)
	purego.RegisterFunc(&release, native.address)
	purego.RegisterFunc(&responds, native.address)
	purego.RegisterFunc(&setObject, native.address)
	purego.RegisterFunc(&setNumber, native.address)
	purego.RegisterFunc(&newHandle, native.address)
	purego.RegisterFunc(&newAttachment, native.address)
	purego.RegisterFunc(&fromCString, native.address)
	purego.RegisterFunc(&fromObject, native.address)
	sel := native.selector

	var handle, attachment, device, mac objcID
	cleaned := false
	committed := false
	cleanup := func() {
		if cleaned {
			return
		}
		cleaned = true
		if mac != 0 {
			release(mac, sel("release"))
		}
		if device != 0 {
			release(device, sel("release"))
		}
		if attachment != 0 {
			release(attachment, sel("release"))
		}
		if handle != 0 {
			release(handle, sel("release"))
		}
		_ = network.Close()
	}
	defer func() {
		if !committed {
			cleanup()
		}
	}()

	// Go owns the descriptor so cleanup can close it after the native handle.
	handle = newHandle(send(objcID(native.getClass("NSFileHandle")), sel("alloc")), sel("initWithFileDescriptor:closeOnDealloc:"), int32(network.fd.Fd()), false)
	if handle == 0 {
		return nil, errors.New("create network file handle")
	}
	attachment = newAttachment(send(objcID(native.getClass("VZFileHandleNetworkDeviceAttachment")), sel("alloc")), sel("initWithFileHandle:"), handle)
	if attachment == 0 {
		return nil, errors.New("create Virtualization.framework file-handle network attachment")
	}
	if network.mtu != 1500 {
		maximumMTU := sel("setMaximumTransmissionUnit:")
		if !responds(attachment, sel("respondsToSelector:"), maximumMTU) {
			return nil, fmt.Errorf("network attachment does not support MTU %d", network.mtu)
		}
		setNumber(attachment, maximumMTU, uint64(network.mtu))
	}
	device = send(objcID(native.getClass("VZVirtioNetworkDeviceConfiguration")), sel("new"))
	if device == 0 {
		return nil, errors.New("create Virtio network device")
	}
	text := fromCString(objcID(native.getClass("NSString")), sel("stringWithUTF8String:"), network.mac.String())
	mac = fromObject(send(objcID(native.getClass("VZMACAddress")), sel("alloc")), sel("initWithString:"), text)
	if mac == 0 {
		return nil, errors.New("create network MAC address")
	}
	setObject(device, sel("setAttachment:"), attachment)
	setObject(device, sel("setMACAddress:"), mac)
	devices := fromObject(objcID(native.getClass("NSArray")), sel("arrayWithObject:"), device)
	setObject(config, sel("setNetworkDevices:"), devices)
	committed = true
	return cleanup, nil
}
