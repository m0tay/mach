package worker

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/ebitengine/purego"
)

const virtualizationFramework = "/System/Library/Frameworks/Virtualization.framework/Virtualization"

type objcClass uintptr
type objcSelector uintptr
type autoreleasePool uintptr

func probe() (Capabilities, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	objc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return Capabilities{}, fmt.Errorf("load Objective-C runtime: %w", err)
	}
	// Keep native libraries loaded until this process exits, since loading
	// the framework registers Objective-C classes for the process lifetime.
	if _, err := purego.Dlopen(virtualizationFramework, purego.RTLD_NOW|purego.RTLD_LOCAL); err != nil {
		return Capabilities{}, fmt.Errorf("load Virtualization.framework: %w", err)
	}

	var getClass func(string) objcClass
	var selector func(string) objcSelector
	var pushPool func() autoreleasePool
	var popPool func(autoreleasePool)
	purego.RegisterLibFunc(&getClass, objc, "objc_getClass")
	purego.RegisterLibFunc(&selector, objc, "sel_registerName")
	purego.RegisterLibFunc(&pushPool, objc, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&popPool, objc, "objc_autoreleasePoolPop")

	pool := pushPool()
	defer popPool(pool)

	vm := getClass("VZVirtualMachine")
	config := getClass("VZVirtualMachineConfiguration")
	if vm == 0 || config == 0 {
		return Capabilities{}, errors.New("Virtualization.framework classes are unavailable")
	}
	var sendBool func(objcClass, objcSelector) bool
	var sendUint64 func(objcClass, objcSelector) uint64
	messageSend, err := purego.Dlsym(objc, "objc_msgSend")
	if err != nil {
		return Capabilities{}, fmt.Errorf("bind objc_msgSend: %w", err)
	}
	purego.RegisterFunc(&sendBool, messageSend)
	purego.RegisterFunc(&sendUint64, messageSend)
	if !sendBool(vm, selector("isSupported")) {
		return Capabilities{}, errors.New("Virtualization.framework reports this host is unsupported")
	}
	return Capabilities{
		MinimumCPUs:        sendUint64(config, selector("minimumAllowedCPUCount")),
		MaximumCPUs:        sendUint64(config, selector("maximumAllowedCPUCount")),
		MinimumMemoryBytes: sendUint64(config, selector("minimumAllowedMemorySize")),
		MaximumMemoryBytes: sendUint64(config, selector("maximumAllowedMemorySize")),
	}, nil
}
