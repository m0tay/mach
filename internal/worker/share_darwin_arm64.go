package worker

import (
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/ebitengine/purego"
)

func attachDirectoryShares(native objcRuntime, config objcID, shareUsers, rosetta bool) error {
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

	devices := send(objcID(native.getClass("NSMutableArray")), sel("array"))
	stringClass := objcID(native.getClass("NSString"))
	addShare := func(tag string, share objcID) error {
		text := fromCString(stringClass, sel("stringWithUTF8String:"), tag)
		deviceClass := objcID(native.getClass("VZVirtioFileSystemDeviceConfiguration"))
		device := fromObject(send(deviceClass, sel("alloc")), sel("initWithTag:"), text)
		if device == 0 {
			return fmt.Errorf("create VirtioFS device for %s", tag)
		}
		defer release(device, sel("release"))
		setObject(device, sel("setShare:"), share)
		setObject(devices, sel("addObject:"), device)
		return nil
	}
	if shareUsers {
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
		if err := addShare("mach_share", share); err != nil {
			return err
		}
	}
	if rosetta {
		const rosettaInstalled = 2
		class := objcID(native.getClass("VZLinuxRosettaDirectoryShare"))
		if class != 0 && send(class, sel("availability")) == rosettaInstalled {
			var initRosetta func(objcID, objcSelector, *objcID) objcID
			purego.RegisterFunc(&initRosetta, native.address)
			var failure objcID
			share := initRosetta(send(class, sel("alloc")), sel("initWithError:"), &failure)
			runtime.KeepAlive(&failure)
			if share == 0 {
				fmt.Fprintln(os.Stderr, "Could not attach the installed Rosetta runtime")
			} else {
				defer release(share, sel("release"))
				if err := addShare("rosetta", share); err != nil {
					return err
				}
			}
		}
	}
	setObject(config, sel("setDirectorySharingDevices:"), devices)
	return nil
}
