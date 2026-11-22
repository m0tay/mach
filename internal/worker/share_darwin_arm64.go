package worker

import (
	"errors"

	"github.com/ebitengine/purego"
)

func attachUsersShare(native objcRuntime, config objcID) error {
	var send func(objcID, objcSelector) objcID
	var release func(objcID, objcSelector)
	var setObject func(objcID, objcSelector, objcID)
	var fromCString func(objcID, objcSelector, string) objcID
	var fromObject func(objcID, objcSelector, objcID) objcID
	var sharedDirectory func(objcID, objcSelector, objcID, bool) objcID
	purego.RegisterFunc(&send, native.address)
	purego.RegisterFunc(&release, native.address)
	purego.RegisterFunc(&setObject, native.address)
	purego.RegisterFunc(&fromCString, native.address)
	purego.RegisterFunc(&fromObject, native.address)
	purego.RegisterFunc(&sharedDirectory, native.address)
	sel := native.selector

	stringClass := objcID(native.getClass("NSString"))
	path := fromCString(stringClass, sel("stringWithUTF8String:"), "/Users")
	url := fromObject(objcID(native.getClass("NSURL")), sel("fileURLWithPath:"), path)
	directoryClass := objcID(native.getClass("VZSharedDirectory"))
	directory := sharedDirectory(send(directoryClass, sel("alloc")), sel("initWithURL:readOnly:"), url, false)
	if directory == 0 {
		return errors.New("create shared /Users directory")
	}
	defer release(directory, sel("release"))

	shareClass := objcID(native.getClass("VZSingleDirectoryShare"))
	share := fromObject(send(shareClass, sel("alloc")), sel("initWithDirectory:"), directory)
	if share == 0 {
		return errors.New("create VirtioFS directory share")
	}
	defer release(share, sel("release"))

	tag := fromCString(stringClass, sel("stringWithUTF8String:"), "mach_share")
	deviceClass := objcID(native.getClass("VZVirtioFileSystemDeviceConfiguration"))
	device := fromObject(send(deviceClass, sel("alloc")), sel("initWithTag:"), tag)
	if device == 0 {
		return errors.New("create VirtioFS device")
	}
	defer release(device, sel("release"))
	setObject(device, sel("setShare:"), share)
	devices := fromObject(objcID(native.getClass("NSArray")), sel("arrayWithObject:"), device)
	setObject(config, sel("setDirectorySharingDevices:"), devices)
	return nil
}
