package worker

import (
	"errors"
	"net"

	"github.com/ebitengine/purego"
)

func attachNATNetwork(native objcRuntime, config objcID, address string) error {
	macAddress, err := net.ParseMAC(address)
	if err != nil || len(macAddress) != 6 {
		return errors.New("legacy NAT requires a valid 48-bit MAC address")
	}
	var send func(objcID, objcSelector) objcID
	var release func(objcID, objcSelector)
	var fromCString func(objcID, objcSelector, string) objcID
	var fromObject func(objcID, objcSelector, objcID) objcID
	var setObject func(objcID, objcSelector, objcID)
	purego.RegisterFunc(&send, native.address)
	purego.RegisterFunc(&release, native.address)
	purego.RegisterFunc(&fromCString, native.address)
	purego.RegisterFunc(&fromObject, native.address)
	purego.RegisterFunc(&setObject, native.address)
	sel := native.selector

	attachment := send(objcID(native.getClass("VZNATNetworkDeviceAttachment")), sel("new"))
	if attachment == 0 {
		return errors.New("create legacy NAT attachment")
	}
	defer release(attachment, sel("release"))
	device := send(objcID(native.getClass("VZVirtioNetworkDeviceConfiguration")), sel("new"))
	if device == 0 {
		return errors.New("create legacy Virtio network device")
	}
	defer release(device, sel("release"))
	text := fromCString(objcID(native.getClass("NSString")), sel("stringWithUTF8String:"), macAddress.String())
	mac := fromObject(send(objcID(native.getClass("VZMACAddress")), sel("alloc")), sel("initWithString:"), text)
	if mac == 0 {
		return errors.New("create legacy network MAC address")
	}
	defer release(mac, sel("release"))
	setObject(device, sel("setAttachment:"), attachment)
	setObject(device, sel("setMACAddress:"), mac)
	devices := fromObject(objcID(native.getClass("NSArray")), sel("arrayWithObject:"), device)
	setObject(config, sel("setNetworkDevices:"), devices)
	return nil
}
