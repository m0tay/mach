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

type objcID uintptr

type objcRuntime struct {
	getClass func(string) objcClass
	selector func(string) objcSelector
	address  uintptr
}

func withRuntime(run func(objcRuntime) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	objc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return fmt.Errorf("load Objective-C runtime: %w", err)
	}
	if _, err := purego.Dlopen(virtualizationFramework, purego.RTLD_NOW|purego.RTLD_LOCAL); err != nil {
		return fmt.Errorf("load Virtualization.framework: %w", err)
	}

	var native objcRuntime
	var pushPool func() autoreleasePool
	var popPool func(autoreleasePool)
	purego.RegisterLibFunc(&native.getClass, objc, "objc_getClass")
	purego.RegisterLibFunc(&native.selector, objc, "sel_registerName")
	purego.RegisterLibFunc(&pushPool, objc, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&popPool, objc, "objc_autoreleasePoolPop")
	native.address, err = purego.Dlsym(objc, "objc_msgSend")
	if err != nil {
		return fmt.Errorf("bind objc_msgSend: %w", err)
	}
	pool := pushPool()
	defer popPool(pool)
	return run(native)
}

func (native objcRuntime) capabilities() (Capabilities, error) {
	vm := native.getClass("VZVirtualMachine")
	config := native.getClass("VZVirtualMachineConfiguration")
	if vm == 0 || config == 0 {
		return Capabilities{}, errors.New("Virtualization.framework classes are unavailable")
	}
	var sendBool func(objcClass, objcSelector) bool
	var sendUint64 func(objcClass, objcSelector) uint64
	purego.RegisterFunc(&sendBool, native.address)
	purego.RegisterFunc(&sendUint64, native.address)
	if !sendBool(vm, native.selector("isSupported")) {
		return Capabilities{}, errors.New("Virtualization.framework reports this host is unsupported")
	}
	return Capabilities{
		MinimumCPUs:        sendUint64(config, native.selector("minimumAllowedCPUCount")),
		MaximumCPUs:        sendUint64(config, native.selector("maximumAllowedCPUCount")),
		MinimumMemoryBytes: sendUint64(config, native.selector("minimumAllowedMemorySize")),
		MaximumMemoryBytes: sendUint64(config, native.selector("maximumAllowedMemorySize")),
	}, nil
}

func probe() (Capabilities, error) {
	var limits Capabilities
	err := withRuntime(func(native objcRuntime) error {
		var err error
		limits, err = native.capabilities()
		return err
	})
	return limits, err
}
