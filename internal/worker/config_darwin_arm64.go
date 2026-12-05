package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ebitengine/purego"
)

func validateConfiguration(path string, cpus, memory uint64) error {
	return withConfiguration(path, cpus, memory, bootOptions{}, func(objcRuntime, objcID, func(string, objcID) error) error {
		return nil
	})
}

func withConfiguration(path string, cpus, memory uint64, options bootOptions, use func(objcRuntime, objcID, func(string, objcID) error) error) error {
	return withRuntime(func(native objcRuntime) error {
		limits, err := native.capabilities()
		if err != nil {
			return err
		}
		if cpus < limits.MinimumCPUs || cpus > limits.MaximumCPUs ||
			memory < limits.MinimumMemoryBytes || memory > limits.MaximumMemoryBytes {
			return fmt.Errorf("requested CPU count or memory is outside host limits")
		}

		var send func(objcID, objcSelector) objcID
		var release func(objcID, objcSelector)
		var setObject func(objcID, objcSelector, objcID)
		var setNumber func(objcID, objcSelector, uint64)
		var fromCString func(objcID, objcSelector, string) objcID
		var fromObject func(objcID, objcSelector, objcID) objcID
		var addObject func(objcID, objcSelector, objcID)
		var attachDisk func(objcID, objcSelector, objcID, bool, int64, int64, *objcID) objcID
		var createVariableStore func(objcID, objcSelector, objcID, uint64, *objcID) objcID
		var validate func(objcID, objcSelector, *objcID) bool
		var utf8 func(objcID, objcSelector) string
		purego.RegisterFunc(&send, native.address)
		purego.RegisterFunc(&release, native.address)
		purego.RegisterFunc(&setObject, native.address)
		purego.RegisterFunc(&setNumber, native.address)
		purego.RegisterFunc(&fromCString, native.address)
		purego.RegisterFunc(&fromObject, native.address)
		purego.RegisterFunc(&addObject, native.address)
		purego.RegisterFunc(&attachDisk, native.address)
		purego.RegisterFunc(&createVariableStore, native.address)
		purego.RegisterFunc(&validate, native.address)
		purego.RegisterFunc(&utf8, native.address)
		sel := native.selector
		describe := func(operation string, failure objcID) error {
			description := send(failure, sel("localizedDescription"))
			if description == 0 {
				return fmt.Errorf("%s failed", operation)
			}
			return fmt.Errorf("%s: %s", operation, utf8(description, sel("UTF8String")))
		}

		config := send(objcID(native.getClass("VZVirtualMachineConfiguration")), sel("new"))
		boot := send(objcID(native.getClass("VZEFIBootLoader")), sel("new"))
		defer release(config, sel("release"))
		defer release(boot, sel("release"))
		if config == 0 || boot == 0 {
			return fmt.Errorf("create EFI VM configuration")
		}
		setNumber(config, sel("setCPUCount:"), cpus)
		setNumber(config, sel("setMemorySize:"), memory)

		variablePath, exists, cleanup, err := prepareEFIVariables(path, options.persistentEFI)
		if err != nil {
			return err
		}
		defer cleanup()
		variableText := fromCString(objcID(native.getClass("NSString")), sel("stringWithUTF8String:"), variablePath)
		variableURL := fromObject(objcID(native.getClass("NSURL")), sel("fileURLWithPath:"), variableText)
		variableClass := objcID(native.getClass("VZEFIVariableStore"))
		var variableStore objcID
		if exists {
			variableStore = fromObject(send(variableClass, sel("alloc")), sel("initWithURL:"), variableURL)
		} else {
			var variableFailure objcID
			variableStore = createVariableStore(send(variableClass, sel("alloc")), sel("initCreatingVariableStoreAtURL:options:error:"), variableURL, 0, &variableFailure)
			runtime.KeepAlive(&variableFailure)
			if variableStore == 0 {
				return describe("create EFI variable store", variableFailure)
			}
		}
		if variableStore == 0 {
			return fmt.Errorf("open EFI variable store")
		}
		defer release(variableStore, sel("release"))
		setObject(boot, sel("setVariableStore:"), variableStore)
		setObject(config, sel("setBootLoader:"), boot)

		text := fromCString(objcID(native.getClass("NSString")), sel("stringWithUTF8String:"), path)
		if text == 0 {
			return fmt.Errorf("encode raw disk path as UTF-8")
		}
		url := fromObject(objcID(native.getClass("NSURL")), sel("fileURLWithPath:"), text)
		if url == 0 {
			return fmt.Errorf("create raw disk URL")
		}
		var failure objcID
		diskClass := objcID(native.getClass("VZDiskImageStorageDeviceAttachment"))
		caching, synchronization := diskAttachmentModes()
		attachSelector := sel("initWithURL:readOnly:cachingMode:synchronizationMode:error:")
		disk := attachDisk(send(diskClass, sel("alloc")), attachSelector, url, !options.writable, caching, synchronization, &failure)
		runtime.KeepAlive(&failure)
		if disk == 0 {
			return describe("attach raw disk", failure)
		}
		defer release(disk, sel("release"))
		blockClass := objcID(native.getClass("VZVirtioBlockDeviceConfiguration"))
		block := fromObject(send(blockClass, sel("alloc")), sel("initWithAttachment:"), disk)
		if block == 0 {
			return fmt.Errorf("create Virtio block device")
		}
		defer release(block, sel("release"))
		array := objcID(native.getClass("NSArray"))
		mutableArray := objcID(native.getClass("NSMutableArray"))
		devices := send(mutableArray, sel("array"))
		addObject(devices, sel("addObject:"), block)
		seedPath := options.seedPath
		if seedPath == "" {
			seedPath = filepath.Join(filepath.Dir(path), "cidata.iso")
		}
		if seedInfo, seedErr := os.Stat(seedPath); seedErr == nil && seedInfo.Mode().IsRegular() && seedInfo.Size() != 0 {
			seedText := fromCString(objcID(native.getClass("NSString")), sel("stringWithUTF8String:"), seedPath)
			seedURL := fromObject(objcID(native.getClass("NSURL")), sel("fileURLWithPath:"), seedText)
			failure = 0
			seedDisk := attachDisk(send(diskClass, sel("alloc")), attachSelector, seedURL, true, caching, synchronization, &failure)
			runtime.KeepAlive(&failure)
			if seedDisk == 0 {
				return describe("attach cloud-init seed", failure)
			}
			defer release(seedDisk, sel("release"))
			seedBlock := fromObject(send(blockClass, sel("alloc")), sel("initWithAttachment:"), seedDisk)
			if seedBlock == 0 {
				return fmt.Errorf("create cloud-init block device")
			}
			defer release(seedBlock, sel("release"))
			addObject(devices, sel("addObject:"), seedBlock)
		} else if options.seedPath != "" {
			return fmt.Errorf("explicit cloud-init seed is missing or invalid: %s", seedPath)
		} else if seedErr != nil && !os.IsNotExist(seedErr) {
			return fmt.Errorf("inspect cloud-init seed: %w", seedErr)
		}
		setObject(config, sel("setStorageDevices:"), devices)

		socket := send(objcID(native.getClass("VZVirtioSocketDeviceConfiguration")), sel("new"))
		if socket == 0 {
			return fmt.Errorf("create Virtio socket device")
		}
		defer release(socket, sel("release"))
		sockets := fromObject(array, sel("arrayWithObject:"), socket)
		setObject(config, sel("setSocketDevices:"), sockets)

		entropy := send(objcID(native.getClass("VZVirtioEntropyDeviceConfiguration")), sel("new"))
		if entropy == 0 {
			return fmt.Errorf("create entropy device")
		}
		defer release(entropy, sel("release"))
		setObject(config, sel("setEntropyDevices:"), fromObject(array, sel("arrayWithObject:"), entropy))

		balloon := send(objcID(native.getClass("VZVirtioTraditionalMemoryBalloonDeviceConfiguration")), sel("new"))
		if balloon == 0 {
			return fmt.Errorf("create memory balloon device")
		}
		defer release(balloon, sel("release"))
		setObject(config, sel("setMemoryBalloonDevices:"), fromObject(array, sel("arrayWithObject:"), balloon))

		if options.shareUsers || options.rosetta {
			if err := attachDirectoryShares(native, config, options.shareUsers, options.rosetta); err != nil {
				return err
			}
		}
		if options.network != nil {
			cleanupNetwork, err := attachNetwork(native, config, *options.network)
			if err != nil {
				return err
			}
			// vmnet reservations and forwarding rules live only as long as the
			// native network object. Keep it through validation, VM execution,
			// and shutdown rather than releasing it after configuration.
			defer cleanupNetwork()
		}
		if options.natMAC != "" {
			if err := attachNATNetwork(native, config, options.natMAC); err != nil {
				return err
			}
		}
		if options.consolePath != "" {
			cleanupConsole, err := attachConsole(native, config, options.consolePath)
			if err != nil {
				return err
			}
			defer cleanupConsole()
		}
		failure = 0
		ok := validate(config, sel("validateWithError:"), &failure)
		runtime.KeepAlive(&failure)
		if !ok {
			return describe("validate VM configuration", failure)
		}
		return use(native, config, describe)
	})
}
