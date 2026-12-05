package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/guest"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type virtioDial func(context.Context) (*os.File, func(), error)

var errUnexpectedAgentIdentity = errors.New("unexpected guest agent identity")

const (
	seedIdentityCapability = "seed-identity-v1"
	cloneCapabilityFile    = "mach-clone-capability"
	cloneCapability        = seedIdentityCapability + "\n"
)

func newVirtioDialer(native objcRuntime, vm objcID, describe func(string, objcID) error, pump func()) (virtioDial, error) {
	var send func(objcID, objcSelector) objcID
	var atIndex func(objcID, objcSelector, uint64) objcID
	var sendFD func(objcID, objcSelector) int32
	var release func(objcID, objcSelector)
	var connect func(objcID, objcSelector, uint32, *completionBlock)
	purego.RegisterFunc(&send, native.address)
	purego.RegisterFunc(&atIndex, native.address)
	purego.RegisterFunc(&sendFD, native.address)
	purego.RegisterFunc(&release, native.address)
	purego.RegisterFunc(&connect, native.address)
	sel := native.selector

	devices := send(vm, sel("socketDevices"))
	if devices == 0 {
		return nil, errors.New("VM has no Virtio socket device")
	}
	// The validated EFI configuration supplies exactly one Virtio socket device.
	socket := atIndex(devices, sel("objectAtIndex:"), 0)
	type result struct {
		connection objcID
		err        error
	}
	ready := make(chan result, 1)
	waiting := false
	block, err := newCompletionBlock("v24@?0@8@16", func(_ *completionBlock, connection, failure objcID) {
		if !waiting {
			return
		}
		if failure != 0 || connection == 0 {
			ready <- result{err: describe("connect guest Virtio socket", failure)}
			return
		}
		ready <- result{connection: send(connection, sel("retain"))}
	})
	if err != nil {
		return nil, err
	}
	var abandoned bool
	return func(ctx context.Context) (*os.File, func(), error) {
		if abandoned {
			return nil, nil, errors.New("previous native connection request timed out")
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		waiting = true
		defer func() { waiting = false }()
		connect(socket, sel("connectToPort:completionHandler:"), uint32(guest.Port), block)
		for {
			select {
			case attempt := <-ready:
				if attempt.err != nil {
					return nil, nil, attempt.err
				}
				closeNative := func() { release(attempt.connection, sel("release")) }
				fd := sendFD(attempt.connection, sel("fileDescriptor"))
				file, err := duplicateVirtio(int(fd))
				if err != nil {
					closeNative()
					return nil, nil, err
				}
				return file, closeNative, nil
			default:
				if err := ctx.Err(); err != nil {
					abandoned = true
					return nil, nil, err
				}
				pump()
			}
		}
	}, nil
}

func duplicateVirtio(nativeFD int) (*os.File, error) {
	fd, err := unix.FcntlInt(uintptr(nativeFD), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("duplicate guest Virtio descriptor: %w", err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("set guest Virtio descriptor nonblocking: %w", err)
	}
	return os.NewFile(uintptr(fd), "virtio-guest"), nil
}

func waitForAgent(ctx context.Context, dial virtioDial, expected string, retryIdentityMismatch bool, pump func()) (bool, error) {
	var lastErr error
	attempts := 0
	started := time.Now()
	// A Virtio connection can be accepted before the guest agent serves RPCs,
	// so the first Health call may never answer. Start with a short deadline
	// and grow it, retrying on a fresh connection, instead of waiting a fixed 3 s.
	attemptTimeout := 300 * time.Millisecond
	for ctx.Err() == nil {
		file, release, err := dial(ctx)
		if err == nil {
			attempts++
			attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
			attemptTimeout = min(attemptTimeout*2, 3*time.Second)
			var capable bool
			capable, err = healthRPC(attemptCtx, file, expected, pump)
			cancel()
			_ = file.Close()
			release()
			if finishAgentWait(err, retryIdentityMismatch) {
				return capable, err
			}
		}
		lastErr = err
		for until := time.Now().Add(250 * time.Millisecond); ctx.Err() == nil && time.Now().Before(until); {
			pump()
		}
	}
	return false, fmt.Errorf("guest agent did not become reachable after %s (%d health attempts): %w",
		time.Since(started).Round(time.Millisecond), attempts, errors.Join(ErrAgentStartupTimeout, ctx.Err(), lastErr))
}

func finishAgentWait(err error, retryIdentityMismatch bool) bool {
	return err == nil || (errors.Is(err, errUnexpectedAgentIdentity) && !retryIdentityMismatch)
}

func relayGuest(ctx context.Context, listener net.Listener, dial virtioDial, pump, wake func(), running func() bool) error {
	const maxConnections = 32
	accepted := make(chan net.Conn, 1)
	failures := make(chan error, 1)
	relayCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				failures <- err
				return
			}
			select {
			case accepted <- conn:
				wake()
			case <-relayCtx.Done():
				conn.Close()
				return
			}
		}
	}()
	type relay struct {
		local   net.Conn
		guest   *os.File
		release func()
	}
	active := make(map[*relay]struct{})
	finished := make(chan *relay, maxConnections)
	defer func() {
		for item := range active {
			item.local.Close()
			item.guest.Close()
			item.release()
		}
	}()
	for ctx.Err() == nil && running() {
		select {
		case failure := <-failures:
			return failure
		case item := <-finished:
			delete(active, item)
			item.release()
		case local := <-accepted:
			if len(active) == maxConnections {
				local.Close()
				continue
			}
			dialCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			file, release, err := dial(dialCtx)
			stop()
			if err != nil {
				local.Close()
				continue
			}
			item := &relay{local: local, guest: file, release: release}
			active[item] = struct{}{}
			go func() {
				relayBytes(item.local, item.guest)
				finished <- item
				wake()
			}()
		default:
			pump()
		}
	}
	return nil
}

// relayBuffer is the per-direction copy buffer; the default 32 KiB is small for vsock.
const relayBuffer = 256 << 10

func relayBytes(local net.Conn, guest *os.File) {
	done := make(chan struct{}, 2)
	go func() {
		io.CopyBuffer(struct{ io.Writer }{guest}, struct{ io.Reader }{local}, make([]byte, relayBuffer))
		done <- struct{}{}
	}()
	go func() {
		io.CopyBuffer(struct{ io.Writer }{local}, struct{ io.Reader }{guest}, make([]byte, relayBuffer))
		done <- struct{}{}
	}()
	<-done
	local.Close()
	guest.Close()
	<-done
}

func healthRPC(ctx context.Context, file *os.File, expected string, pump func()) (bool, error) {
	capable := false
	err := callAgent(ctx, file, pump, func(client api.GuestServiceClient) error {
		response, err := client.Health(ctx, &api.HealthRequest{})
		if err == nil && response.GetMachineId() != expected {
			err = fmt.Errorf("%w: guest agent identifies as %q, expected %q", errUnexpectedAgentIdentity, response.GetMachineId(), expected)
		}
		if err == nil {
			for _, capability := range response.GetCapabilities() {
				capable = capable || capability == seedIdentityCapability
			}
		}
		return err
	})
	return capable, err
}

func recordCloneCapability(directory string) error {
	temporary, err := os.CreateTemp(directory, ".clone-capability-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(0o600); err == nil {
		_, err = temporary.WriteString(cloneCapability)
	}
	if err == nil {
		err = temporary.Sync()
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(directory, cloneCapabilityFile))
}

func shutdownAgent(ctx context.Context, dial virtioDial, pump func()) error {
	file, release, err := dial(ctx)
	if err != nil {
		return err
	}
	defer release()
	defer file.Close()
	return callAgent(ctx, file, pump, func(client api.GuestServiceClient) error {
		_, err := client.Shutdown(ctx, &api.ShutdownRequest{})
		return err
	})
}

func callAgent(ctx context.Context, file *os.File, pump func(), call func(api.GuestServiceClient) error) error {
	var single sync.Once
	client, err := grpc.NewClient("passthrough:///virtio-guest",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			var conn net.Conn
			single.Do(func() { conn = virtioConnection{file} })
			if conn == nil {
				return nil, errors.New("guest Virtio connection has already been used")
			}
			return conn, nil
		}),
	)
	if err != nil {
		return err
	}
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		done <- call(api.NewGuestServiceClient(client))
	}()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		default:
			pump()
		}
	}
}

type virtioConnection struct{ *os.File }

func (virtioConnection) LocalAddr() net.Addr  { return virtioAddress("host") }
func (virtioConnection) RemoteAddr() net.Addr { return virtioAddress("guest") }

type virtioAddress string

func (a virtioAddress) Network() string { return "vsock" }
func (a virtioAddress) String() string  { return string(a) }
