package worker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/guest"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func checkAgentHealth(ctx context.Context, native objcRuntime, vm objcID, expected string, describe func(string, objcID) error, pump func()) error {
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
		return errors.New("VM has no Virtio socket device")
	}
	// The validated EFI configuration supplies exactly one Virtio socket device.
	socket := atIndex(devices, sel("objectAtIndex:"), 0)

	type result struct {
		connection objcID
		err        error
	}
	ready := make(chan result, 1)
	block, err := newCompletionBlock("v24@?0@8@16", func(_ *completionBlock, connection, failure objcID) {
		if failure != 0 || connection == 0 {
			ready <- result{err: describe("connect guest Virtio socket", failure)}
			return
		}
		ready <- result{connection: send(connection, sel("retain"))}
	})
	if err != nil {
		return err
	}
	var lastErr error
	for ctx.Err() == nil {
		connect(socket, sel("connectToPort:completionHandler:"), uint32(guest.Port), block)
		for ctx.Err() == nil {
			select {
			case attempt := <-ready:
				if attempt.connection != 0 {
					defer release(attempt.connection, sel("release"))
					fd := sendFD(attempt.connection, sel("fileDescriptor"))
					return healthRPC(ctx, int(fd), expected, pump)
				}
				lastErr = attempt.err
			default:
				pump()
				continue
			}
			break
		}
		for until := time.Now().Add(250 * time.Millisecond); ctx.Err() == nil && time.Now().Before(until); {
			pump()
		}
	}
	return fmt.Errorf("guest agent did not become reachable: %w", errors.Join(ctx.Err(), lastErr))
}

func healthRPC(ctx context.Context, nativeFD int, expected string, pump func()) error {
	fd, err := unix.FcntlInt(uintptr(nativeFD), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("duplicate guest Virtio descriptor: %w", err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return fmt.Errorf("set guest Virtio descriptor nonblocking: %w", err)
	}
	file := os.NewFile(uintptr(fd), "virtio-guest")
	defer file.Close()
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
		response, err := api.NewGuestServiceClient(client).Health(ctx, &api.HealthRequest{})
		if err == nil && response.GetMachineId() != expected {
			err = fmt.Errorf("guest agent identifies as %q, expected %q", response.GetMachineId(), expected)
		}
		done <- err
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
