package control

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ServeDockerRelay exposes the selected fixture's Docker socket in its
// isolated state directory until the foreground command is stopped.
func ServeDockerRelay(ctx context.Context, root, machine string, stderr io.Writer) error {
	return serveDockerRelay(ctx, root, machine, stderr, false)
}

// ServeManagedDockerRelay runs the controller-owned compatibility relay for a
// protected infrastructure VM. It is invoked only by the hidden worker mode.
func ServeManagedDockerRelay(ctx context.Context, root, machine string, stderr io.Writer) error {
	return serveDockerRelay(ctx, root, machine, stderr, true)
}

func serveDockerRelay(ctx context.Context, root, machine string, stderr io.Writer, protected bool) error {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if !protected {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		defaultRoot := filepath.Join(home, ".mach")
		if canonical, err := filepath.EvalSymlinks(defaultRoot); err == nil {
			defaultRoot = canonical
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if resolved == defaultRoot {
			return status.Error(codes.FailedPrecondition, "Docker relay requires a separate Go fixture state directory")
		}
	}
	conn, err := Connect(resolved)
	if err != nil {
		return err
	}
	defer conn.Close()
	check, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	info, err := api.NewSystemServiceClient(conn).Status(check, &api.StatusRequest{})
	if err != nil {
		return err
	}
	if !protected && !info.GetManagedVmCreation() {
		return status.Error(codes.Unavailable, "Docker relay requires an opted-in Go fixture controller")
	}
	client := api.NewMachineServiceClient(conn)
	selected, err := client.GetMachine(check, &api.GetMachineRequest{Name: machine})
	if err != nil {
		return err
	}
	id := selected.GetMachine().GetId()
	if id == "" || selected.GetMachine().GetSystem() != protected {
		if protected {
			return status.Error(codes.FailedPrecondition, "managed Docker relay requires a protected infrastructure VM")
		}
		return status.Error(codes.FailedPrecondition, "Docker relay requires a regular fixture VM")
	}
	if protected {
		if err := authorizeManagedDockerRelay(resolved, id); err != nil {
			return status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	listener, err := listenLocal(filepath.Join(resolved, "run", "docker.sock"))
	if err != nil {
		return err
	}
	defer listener.Close()
	return serveDockerConnections(ctx, listener, client, id, stderr)
}

func authorizeManagedDockerRelay(root, requestedID string) error {
	state, err := legacy.Load(root)
	if err != nil {
		return fmt.Errorf("load Docker compatibility state: %w", err)
	}
	machine, err := selectLegacyDockerMachine(root, state.Machines)
	if err != nil {
		return fmt.Errorf("select imported Docker compatibility machine: %w", err)
	}
	policy, present, err := readDockerPolicy(root)
	if err != nil {
		return fmt.Errorf("read Docker compatibility policy: %w", err)
	}
	if !present || !policy.Enabled {
		return errors.New("managed Docker relay requires explicit enabled policy")
	}
	if requestedID != machine.ID || policy.MachineID != machine.ID || policy.Name != machine.Config.Name {
		return errors.New("managed Docker relay policy does not match the selected imported machine")
	}
	return nil
}

func serveDockerConnections(ctx context.Context, listener net.Listener, client api.MachineServiceClient, id string, stderr io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	active := make(chan struct{}, 32)
	var output sync.Mutex
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case active <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		workers.Go(func() {
			defer func() { <-active }()
			defer conn.Close()
			if err := proxyDockerConnection(ctx, client, id, conn.(*net.UnixConn)); err != nil && ctx.Err() == nil {
				output.Lock()
				fmt.Fprintf(stderr, "Docker relay: %s\n", status.Convert(err).Message())
				output.Unlock()
			}
		})
	}
}

func proxyDockerConnection(ctx context.Context, client api.MachineServiceClient, id string, conn *net.UnixConn) error {
	return proxyMachineConnection(ctx, client, id, conn, "unix", "/var/run/docker.sock")
}

func proxyMachineConnection(ctx context.Context, client api.MachineServiceClient, id string, conn net.Conn, network, address string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	stream, err := client.Proxy(ctx)
	if err != nil {
		return err
	}
	request := &api.ProxyRequest{Payload: &api.ProxyRequest_Open{Open: &api.ProxyOpen{
		Machine: id, Network: network, Address: address,
	}}}
	err = stream.Send(request)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	inputErr := make(chan error, 1)
	if err == nil {
		go func() {
			if err := sendDockerBytes(stream, conn); err != nil && !errors.Is(err, io.EOF) {
				inputErr <- err
				cancel()
			}
		}()
	}
	for {
		chunk, err := stream.Recv()
		if err != nil {
			select {
			case err := <-inputErr:
				return err
			default:
			}
			if errors.Is(err, io.EOF) {
				if writer, ok := conn.(interface{ CloseWrite() error }); ok {
					return writer.CloseWrite()
				}
				return nil
			}
			return err
		}
		data := chunk.GetData()
		n, err := conn.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
	}
}

func sendDockerBytes(stream api.MachineService_ProxyClient, conn io.Reader) error {
	buffer := make([]byte, maxGuestStreamChunk)
	for {
		n, err := conn.Read(buffer)
		if n > 0 {
			if sendErr := stream.Send(&api.ProxyRequest{Payload: &api.ProxyRequest_Data{Data: bytes.Clone(buffer[:n])}}); sendErr != nil {
				return sendErr
			}
		}
		if errors.Is(err, io.EOF) {
			return stream.CloseSend()
		}
		if err != nil {
			return err
		}
	}
}
