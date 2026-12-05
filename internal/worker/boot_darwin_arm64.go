package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"structs"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// A global block lives until this single-use process exits. The block holds
// native pointers only. The invoke trampoline retains the Go callback.
type completionBlock struct {
	_          structs.HostLayout
	class      uintptr
	flags      uint32
	reserved   uint32
	invoke     uintptr
	descriptor *blockDescriptor
}

type blockDescriptor struct {
	_         structs.HostLayout
	reserved  uintptr
	size      uintptr
	signature *byte
}

func newCompletionBlock(encoding string, callback any) (*completionBlock, error) {
	const blockFlags = 1<<28 | 1<<30 // BLOCK_IS_GLOBAL | BLOCK_HAS_SIGNATURE
	class, err := purego.Dlsym(purego.RTLD_DEFAULT, "_NSConcreteGlobalBlock")
	if err != nil {
		return nil, fmt.Errorf("resolve global block class: %w", err)
	}
	var allocateBlock func(uintptr, uintptr) *completionBlock
	var allocateDescriptor func(uintptr, uintptr) *blockDescriptor
	var duplicateString func(string) *byte
	purego.RegisterLibFunc(&allocateBlock, purego.RTLD_DEFAULT, "calloc")
	purego.RegisterLibFunc(&allocateDescriptor, purego.RTLD_DEFAULT, "calloc")
	purego.RegisterLibFunc(&duplicateString, purego.RTLD_DEFAULT, "strdup")
	descriptor := allocateDescriptor(1, unsafe.Sizeof(blockDescriptor{}))
	block := allocateBlock(1, unsafe.Sizeof(completionBlock{}))
	signature := duplicateString(encoding)
	if descriptor == nil || block == nil || signature == nil {
		return nil, errors.New("allocate VM completion block")
	}
	descriptor.size = unsafe.Sizeof(*block)
	descriptor.signature = signature
	*block = completionBlock{
		class: class, flags: blockFlags, invoke: purego.NewCallback(callback), descriptor: descriptor,
	}
	return block, nil
}

func bootSmoke(ctx context.Context, path string, cpus, memory uint64, options bootOptions) error {
	return withConfiguration(path, cpus, memory, options, func(native objcRuntime, config objcID, describe func(string, objcID) error) error {
		var isMainThread func() int32
		purego.RegisterLibFunc(&isMainThread, purego.RTLD_DEFAULT, "pthread_main_np")
		if isMainThread() == 0 {
			return errors.New("VM lifecycle worker must run on the native main thread")
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return fmt.Errorf("load CoreFoundation: %w", err)
		}
		var makeString func(uintptr, string, uint32) uintptr
		var releaseCF func(uintptr)
		var runLoop func(uintptr, float64, bool) int32
		var mainLoop func() uintptr
		var wakeLoop func(uintptr)
		purego.RegisterLibFunc(&makeString, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&releaseCF, cf, "CFRelease")
		purego.RegisterLibFunc(&runLoop, cf, "CFRunLoopRunInMode")
		purego.RegisterLibFunc(&mainLoop, cf, "CFRunLoopGetMain")
		purego.RegisterLibFunc(&wakeLoop, cf, "CFRunLoopWakeUp")
		const utf8 = 0x08000100
		mode := makeString(0, "kCFRunLoopDefaultMode", utf8)
		if mode == 0 {
			return errors.New("create VM run loop mode")
		}
		defer releaseCF(mode)

		var send func(objcID, objcSelector) objcID
		var vmState func(objcID, objcSelector) int64
		var sendObject func(objcID, objcSelector, objcID) objcID
		var sendBlock func(objcID, objcSelector, *completionBlock)
		var release func(objcID, objcSelector)
		purego.RegisterFunc(&send, native.address)
		purego.RegisterFunc(&vmState, native.address)
		purego.RegisterFunc(&sendObject, native.address)
		purego.RegisterFunc(&sendBlock, native.address)
		purego.RegisterFunc(&release, native.address)
		sel := native.selector
		vmClass := objcID(native.getClass("VZVirtualMachine"))
		vm := sendObject(send(vmClass, sel("alloc")), sel("initWithConfiguration:"), config)
		if vm == 0 {
			return errors.New("create native VM")
		}
		defer release(vm, sel("release"))

		// Return as soon as a source runs, and let other goroutines interrupt
		// the 50 ms wait so relayed connections are not delayed by the slice.
		pump := func() { runLoop(mode, 0.05, true) }
		// Virtio connect completions arrive through the main run loop without
		// ending a long slice early, so dial waits use a short slice; the idle
		// relay loop keeps the long one and is woken explicitly.
		dialPump := func() { runLoop(mode, 0.002, true) }
		wake := func() { wakeLoop(mainLoop()) }
		runOperation := func(operationCtx context.Context, selector, operation string) error {
			if err := operationCtx.Err(); err != nil {
				return err
			}
			done := make(chan error, 1)
			block, err := newCompletionBlock("v16@?0@8", func(_ *completionBlock, failure objcID) {
				var result error
				if failure != 0 {
					result = describe(operation, failure)
				}
				select {
				case done <- result:
				default:
				}
			})
			if err != nil {
				return err
			}
			sendBlock(vm, sel(selector), block)
			for {
				select {
				case err := <-done:
					return err
				case <-operationCtx.Done():
					return fmt.Errorf("%s: %w", operation, operationCtx.Err())
				default:
					pump()
				}
			}
		}
		startCtx, cancelStart := context.WithTimeout(ctx, 30*time.Second)
		err = runOperation(startCtx, "startWithCompletionHandler:", "start VM")
		cancelStart()
		if err != nil {
			return err
		}

		var healthErr error
		if options.expectedAgent != "" {
			healthCtx, cancelHealth := context.WithTimeout(ctx, options.startupTimeout())
			dial, err := newVirtioDialer(native, vm, describe, dialPump)
			if err != nil {
				healthErr = err
			} else {
				var cloneCapable bool
				cloneCapable, healthErr = waitForAgent(healthCtx, dial, options.expectedAgent, options.writable, pump)
				if healthErr == nil && options.recordCloneCapability && cloneCapable {
					healthErr = recordCloneCapability(filepath.Dir(path))
				}
			}
			cancelHealth()
			healthErr = withConsoleTail(healthErr, options.consolePath)
			if healthErr == nil && options.listener != nil {
				healthErr = relayGuest(ctx, options.listener, dial, pump, wake, func() bool { return vmState(vm, sel("state")) != 0 })
				if vmState(vm, sel("state")) != 0 {
					graceful, cancelGraceful := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
					request, cancelRequest := context.WithTimeout(graceful, 3*time.Second)
					shutdownErr := shutdownAgent(request, dial, pump)
					cancelRequest()
					for graceful.Err() == nil && vmState(vm, sel("state")) != 0 {
						pump()
					}
					cancelGraceful()
					if vmState(vm, sel("state")) != 0 {
						fmt.Fprintf(os.Stderr, "Guest did not stop in time. Forcing VM stop (shutdown RPC: %v)\n", shutdownErr)
					}
				}
			}
		}
		// VZVirtualMachineStateStopped is zero.
		if vmState(vm, sel("state")) == 0 {
			return healthErr
		}
		stopCtx, cancelStop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancelStop()
		return errors.Join(healthErr, runOperation(stopCtx, "stopWithCompletionHandler:", "stop VM"))
	})
}
