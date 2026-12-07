package control

import (
	"context"
	"errors"
	"io"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var proxyMachineGuestClient = func(s *server, ctx context.Context, name string) (guest.GuestServiceClient, func() error, error) {
	return s.machineGuestClient(ctx, name)
}

func (s *server) Proxy(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse]) error {
	first, err := stream.Recv()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	open := first.GetOpen()
	if open == nil || open.GetAddress() == "" || (open.GetNetwork() != "unix" && open.GetNetwork() != "tcp") {
		return status.Error(codes.InvalidArgument, "first request must open a guest Unix or loopback TCP endpoint")
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	client, cleanup, err := proxyMachineGuestClient(s, ctx, open.GetMachine())
	if err != nil {
		return err
	}
	defer cleanup()
	target, err := client.Proxy(ctx)
	if err != nil {
		return err
	}
	endpoint := &guest.ProxyOpen{Network: open.GetNetwork(), Address: open.GetAddress()}
	err = target.Send(&guest.ProxyRequest{Payload: &guest.ProxyRequest_Open{Open: endpoint}})
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}

	inputErr := make(chan error, 1)
	if err == nil {
		go func() {
			if err := forwardProxyInput(stream, target); err != nil && !errors.Is(err, io.EOF) {
				inputErr <- err
				cancel()
			}
		}()
	}
	for {
		response, err := target.Recv()
		if err != nil {
			select {
			case sourceErr := <-inputErr:
				return sourceErr
			default:
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		data, ok := response.GetPayload().(*guest.ProxyResponse_Data)
		if !ok || len(data.Data) > maxGuestStreamChunk {
			return status.Error(codes.Internal, "unexpected guest relay response")
		}
		if err := stream.Send(&api.ProxyResponse{Data: data.Data}); err != nil {
			return err
		}
	}
}

func forwardProxyInput(source grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse], target grpc.BidiStreamingClient[guest.ProxyRequest, guest.ProxyResponse]) error {
	for {
		message, err := source.Recv()
		if errors.Is(err, io.EOF) {
			return target.CloseSend()
		}
		if err != nil {
			return err
		}
		data, ok := message.GetPayload().(*api.ProxyRequest_Data)
		if !ok || len(data.Data) > maxGuestStreamChunk {
			return status.Error(codes.InvalidArgument, "expected a relay chunk of at most 64 KiB")
		}
		if err := target.Send(&guest.ProxyRequest{Payload: &guest.ProxyRequest_Data{Data: data.Data}}); err != nil {
			return err
		}
	}
}
