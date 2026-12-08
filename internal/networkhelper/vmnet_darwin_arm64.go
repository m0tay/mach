//go:build darwin && arm64

package networkhelper

import (
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// vmnet.framework values from <vmnet/vmnet.h>.
const (
	vmnetHostMode         = 1000   // VMNET_HOST_MODE
	vmnetSharedMode       = 1001   // VMNET_SHARED_MODE
	vmnetBridgedMode      = 1002   // VMNET_BRIDGED_MODE
	vmnetSuccess          = 1000   // VMNET_SUCCESS
	vmnetPacketsAvailable = 1 << 0 // VMNET_INTERFACE_PACKETS_AVAILABLE
)

// iovec and vmpktdesc mirror <sys/uio.h> and <vmnet/vmnet.h> on arm64.
type iovec struct {
	base uintptr
	len  uint64
}

type vmpktdesc struct {
	size   uint64
	iov    *iovec
	iovcnt uint32
	flags  uint32
}

type vmnetLib struct {
	read  func(ref uintptr, packets *vmpktdesc, count *int32) uint32
	write func(ref uintptr, packets *vmpktdesc, count *int32) uint32
	stop  func(ref uintptr, queue uintptr, done objc.Block) uint32
}

type vmnetInterface struct {
	lib    vmnetLib
	ref    uintptr
	queue  uintptr
	events chan struct{}
	block  objc.Block

	mu     sync.Mutex
	closed bool
	done   chan struct{}
}

func loadLib(path string) (uintptr, error) {
	handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return 0, fmt.Errorf("load %s: %w", path, err)
	}
	return handle, nil
}

// Start creates one vmnet interface for n. It requires root.
func Start(n Network) (Iface, error) {
	vmnet, err := loadLib("/System/Library/Frameworks/vmnet.framework/vmnet")
	if err != nil {
		return nil, err
	}
	system, err := loadLib("/usr/lib/libSystem.B.dylib")
	if err != nil {
		return nil, err
	}

	var dictCreate func(keys, values uintptr, count uint64) uintptr
	var setUint func(dict uintptr, key string, value uint64)
	var setString func(dict uintptr, key string, value string)
	var xpcRelease func(object uintptr)
	var queueCreate func(label string, attr uintptr) uintptr
	var startIface func(desc, queue uintptr, done objc.Block) uintptr
	var setEvents func(ref uintptr, mask uint32, queue uintptr, callback objc.Block) uint32
	lib := vmnetLib{}
	purego.RegisterLibFunc(&dictCreate, system, "xpc_dictionary_create")
	purego.RegisterLibFunc(&setUint, system, "xpc_dictionary_set_uint64")
	purego.RegisterLibFunc(&setString, system, "xpc_dictionary_set_string")
	purego.RegisterLibFunc(&xpcRelease, system, "xpc_release")
	purego.RegisterLibFunc(&queueCreate, system, "dispatch_queue_create")
	purego.RegisterLibFunc(&startIface, vmnet, "vmnet_start_interface")
	purego.RegisterLibFunc(&setEvents, vmnet, "vmnet_interface_set_event_callback")
	purego.RegisterLibFunc(&lib.read, vmnet, "vmnet_read")
	purego.RegisterLibFunc(&lib.write, vmnet, "vmnet_write")
	purego.RegisterLibFunc(&lib.stop, vmnet, "vmnet_stop_interface")

	desc := dictCreate(0, 0, 0)
	if desc == 0 {
		return nil, errors.New("create vmnet interface description")
	}
	defer xpcRelease(desc)
	switch n.Mode {
	case "shared":
		setUint(desc, "vmnet_operation_mode", vmnetSharedMode)
	case "host":
		setUint(desc, "vmnet_operation_mode", vmnetHostMode)
	case "bridged":
		setUint(desc, "vmnet_operation_mode", vmnetBridgedMode)
		setString(desc, "vmnet_shared_interface_name", n.BridgeInterface)
	default:
		return nil, fmt.Errorf("unsupported vmnet mode %q", n.Mode)
	}
	if n.CIDR.IsValid() {
		// vmnet's DHCP serves start+1..end; start is the host gateway. The
		// Mach static pool lies above end, outside vmnet's DHCP range.
		setString(desc, "vmnet_start_address", n.Gateway.String())
		setString(desc, "vmnet_end_address", n.DHCPEnd.String())
		setString(desc, "vmnet_subnet_mask", netmask(n.CIDR))
	}
	// vmnet.h: in bridged mode the physical interface sets the MTU, and an
	// MTU in the interface description makes vmnet_start_interface fail.
	if n.MTU != 0 && n.Mode != "bridged" {
		setUint(desc, "vmnet_mtu", uint64(n.MTU))
	}

	queue := queueCreate("dev.mach.networkd."+n.Name, 0)
	if queue == 0 {
		return nil, errors.New("create vmnet dispatch queue")
	}
	started := make(chan uint32, 1)
	completion := objc.NewBlock(func(_ objc.Block, status uint32, _ uintptr) {
		started <- status
	})
	defer completion.Release()
	ref := startIface(desc, queue, completion)
	if ref == 0 {
		return nil, fmt.Errorf("start vmnet interface %s: vmnet rejected the interface description (mach-networkd must run as root; a bridged interface must be listed by vmnet)", n.Name)
	}
	if status := <-started; status != vmnetSuccess {
		return nil, fmt.Errorf("start vmnet interface %s: status %d", n.Name, status)
	}

	iface := &vmnetInterface{lib: lib, ref: ref, queue: queue, events: make(chan struct{}, 1), done: make(chan struct{})}
	iface.block = objc.NewBlock(func(_ objc.Block, _ uint32, _ uintptr) {
		select {
		case iface.events <- struct{}{}:
		default:
		}
	})
	if status := setEvents(ref, vmnetPacketsAvailable, queue, iface.block); status != vmnetSuccess {
		_ = iface.Close()
		return nil, fmt.Errorf("subscribe to vmnet packets on %s: status %d", n.Name, status)
	}
	return iface, nil
}

func netmask(prefix netip.Prefix) string {
	var b [4]byte
	for i := 0; i < prefix.Bits(); i++ {
		b[i/8] |= 1 << (7 - uint(i%8))
	}
	return netip.AddrFrom4(b).String()
}

// transfer runs one single-packet vmnet_read or vmnet_write on buf and
// returns the packet count and the packet size vmnet reported.
func (v *vmnetInterface) transfer(fn func(uintptr, *vmpktdesc, *int32) uint32, buf []byte, size int) (int32, int, error) {
	var pinner runtime.Pinner
	defer pinner.Unpin()
	iov := &iovec{base: uintptr(unsafe.Pointer(&buf[0])), len: uint64(len(buf))}
	desc := &vmpktdesc{size: uint64(size), iov: iov, iovcnt: 1}
	count := new(int32)
	*count = 1
	pinner.Pin(&buf[0])
	pinner.Pin(iov)
	pinner.Pin(desc)
	pinner.Pin(count)
	status := fn(v.ref, desc, count)
	if status != vmnetSuccess {
		return 0, 0, fmt.Errorf("vmnet status %d", status)
	}
	return *count, int(desc.size), nil
}

// Read returns one frame, draining queued packets before waiting for the
// next packets-available event (one event can announce several packets).
func (v *vmnetInterface) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, errors.New("vmnet read buffer is empty")
	}
	for {
		v.mu.Lock()
		closed := v.closed
		v.mu.Unlock()
		if closed {
			return 0, errors.New("vmnet interface closed")
		}
		count, size, err := v.transfer(v.lib.read, dst, len(dst))
		if err != nil {
			return 0, fmt.Errorf("vmnet read: %w", err)
		}
		if count > 0 {
			return size, nil
		}
		select {
		case <-v.events:
		case <-v.done:
		}
	}
}

func (v *vmnetInterface) Write(src []byte) (int, error) {
	if len(src) == 0 {
		return 0, nil
	}
	count, _, err := v.transfer(v.lib.write, src, len(src))
	if err != nil {
		return 0, fmt.Errorf("vmnet write: %w", err)
	}
	if count != 1 {
		return 0, errors.New("vmnet write: packet not accepted")
	}
	return len(src), nil
}

func (v *vmnetInterface) Close() error {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil
	}
	v.closed = true
	close(v.done)
	v.mu.Unlock()
	stopped := make(chan uint32, 1)
	done := objc.NewBlock(func(_ objc.Block, status uint32) {
		stopped <- status
	})
	defer done.Release()
	if status := v.lib.stop(v.ref, v.queue, done); status != vmnetSuccess {
		return fmt.Errorf("stop vmnet interface: status %d", status)
	}
	status := <-stopped
	// The event block may still be referenced until the stop completes.
	v.block.Release()
	if status != vmnetSuccess {
		return fmt.Errorf("stop vmnet interface: status %d", status)
	}
	return nil
}
