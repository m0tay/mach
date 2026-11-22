package worker

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"github.com/ebitengine/purego"
)

type vmnetConfig uintptr
type vmnetNetwork uintptr

const (
	vmnetHostMode   = 1000
	vmnetSharedMode = 1001
	vmnetSuccess    = 1000
)

func attachNetwork(native objcRuntime, config objcID, options networkOptions) (func(), error) {
	vmnet, err := purego.Dlopen("/System/Library/Frameworks/vmnet.framework/vmnet", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("load vmnet.framework: %w", err)
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("load CoreFoundation: %w", err)
	}
	var createConfig func(uint32, *uint32) vmnetConfig
	var setSubnet func(vmnetConfig, *[4]byte, *[4]byte) uint32
	var reserveDHCP func(vmnetConfig, *[6]byte, *[4]byte) uint32
	var createNetwork func(vmnetConfig, *uint32) vmnetNetwork
	var releaseNetwork func(vmnetNetwork)
	var releaseConfig func(vmnetConfig)
	purego.RegisterLibFunc(&createConfig, vmnet, "vmnet_network_configuration_create")
	purego.RegisterLibFunc(&setSubnet, vmnet, "vmnet_network_configuration_set_ipv4_subnet")
	purego.RegisterLibFunc(&reserveDHCP, vmnet, "vmnet_network_configuration_add_dhcp_reservation")
	purego.RegisterLibFunc(&createNetwork, vmnet, "vmnet_network_create")
	purego.RegisterLibFunc(&releaseNetwork, cf, "CFRelease")
	purego.RegisterLibFunc(&releaseConfig, cf, "CFRelease")

	var status uint32
	mode := uint32(vmnetHostMode)
	if options.shared {
		mode = vmnetSharedMode
	}
	netConfig := createConfig(mode, &status)
	if netConfig == 0 {
		return nil, fmt.Errorf("create vmnet configuration: status %d", status)
	}
	var network vmnetNetwork
	cleanup := func() {
		if network != 0 {
			releaseNetwork(network)
		}
		releaseConfig(netConfig)
	}
	committed := false
	defer func() {
		if !committed {
			cleanup()
		}
	}()
	mask := [4]byte{255, 255, 255, 0}
	if status := setSubnet(netConfig, &options.subnet, &mask); status != vmnetSuccess {
		return nil, fmt.Errorf("configure vmnet subnet: status %d", status)
	}
	if status := reserveDHCP(netConfig, &options.mac, &options.reservation); status != vmnetSuccess {
		return nil, fmt.Errorf("reserve vmnet DHCP address: status %d", status)
	}
	if len(options.forwards) != 0 {
		var addForward func(vmnetConfig, uint8, uint8, uint16, uint16, *[4]byte) uint32
		purego.RegisterLibFunc(&addForward, vmnet, "vmnet_network_configuration_add_port_forwarding_rule")
		for _, rule := range options.forwards {
			status := addForward(netConfig, rule.protocol, syscall.AF_INET, rule.guestPort, rule.hostPort, &options.reservation)
			if status != vmnetSuccess {
				return nil, fmt.Errorf("configure vmnet forwarding for external port %d (protocol %d): status %d", rule.hostPort, rule.protocol, status)
			}
		}
	}
	network = createNetwork(netConfig, &status)
	if network == 0 {
		return nil, fmt.Errorf("create vmnet network: status %d", status)
	}

	var send func(objcID, objcSelector) objcID
	var release func(objcID, objcSelector)
	var initNetwork func(objcID, objcSelector, vmnetNetwork) objcID
	var fromCString func(objcID, objcSelector, string) objcID
	var fromObject func(objcID, objcSelector, objcID) objcID
	var setObject func(objcID, objcSelector, objcID)
	purego.RegisterFunc(&send, native.address)
	purego.RegisterFunc(&release, native.address)
	purego.RegisterFunc(&initNetwork, native.address)
	purego.RegisterFunc(&fromCString, native.address)
	purego.RegisterFunc(&fromObject, native.address)
	purego.RegisterFunc(&setObject, native.address)
	sel := native.selector

	attachmentClass := objcID(native.getClass("VZVmnetNetworkDeviceAttachment"))
	attachment := initNetwork(send(attachmentClass, sel("alloc")), sel("initWithNetwork:"), network)
	if attachment == 0 {
		return nil, errors.New("create Virtualization.framework vmnet attachment")
	}
	defer release(attachment, sel("release"))
	device := send(objcID(native.getClass("VZVirtioNetworkDeviceConfiguration")), sel("new"))
	if device == 0 {
		return nil, errors.New("create Virtio network device")
	}
	defer release(device, sel("release"))
	text := fromCString(objcID(native.getClass("NSString")), sel("stringWithUTF8String:"), net.HardwareAddr(options.mac[:]).String())
	macClass := objcID(native.getClass("VZMACAddress"))
	mac := fromObject(send(macClass, sel("alloc")), sel("initWithString:"), text)
	if mac == 0 {
		return nil, errors.New("create Virtio network MAC address")
	}
	defer release(mac, sel("release"))
	setObject(device, sel("setAttachment:"), attachment)
	setObject(device, sel("setMACAddress:"), mac)
	devices := fromObject(objcID(native.getClass("NSArray")), sel("arrayWithObject:"), device)
	setObject(config, sel("setNetworkDevices:"), devices)
	committed = true
	return cleanup, nil
}
