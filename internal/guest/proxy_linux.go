package guest

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (a *Agent) Proxy(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse]) error {
	select {
	case a.proxies <- struct{}{}:
		defer func() { <-a.proxies }()
	default:
		return status.Error(codes.ResourceExhausted, "guest relay limit reached")
	}
	request, err := stream.Recv()
	if err == io.EOF {
		return status.Error(codes.InvalidArgument, "missing relay endpoint")
	}
	if err != nil {
		return err
	}
	endpoint := request.GetOpen()
	if endpoint == nil {
		return status.Error(codes.InvalidArgument, "first request must open a relay endpoint")
	}
	switch endpoint.GetNetwork() {
	case "unix":
		if !filepath.IsAbs(endpoint.GetAddress()) {
			return status.Error(codes.InvalidArgument, "guest Unix relay requires an absolute path")
		}
	case "tcp":
		host, port, err := net.SplitHostPort(endpoint.GetAddress())
		if err != nil || port == "" || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
			return status.Error(codes.InvalidArgument, "guest TCP relay requires a loopback address and port")
		}
	default:
		return status.Error(codes.InvalidArgument, "guest relay supports unix or loopback tcp")
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(stream.Context(), endpoint.GetNetwork(), endpoint.GetAddress())
	if err != nil {
		return status.Error(codes.Unavailable, err.Error())
	}
	defer conn.Close()
	stop := context.AfterFunc(stream.Context(), func() { conn.Close() })
	defer stop()

	inputErr := make(chan error, 1)
	go func() {
		err := relayInput(stream, conn)
		if err != nil {
			inputErr <- err
			conn.Close()
		}
	}()
	buffer := make([]byte, maxChunk)
	for {
		n, err := conn.Read(buffer)
		if n > 0 {
			chunk := append([]byte(nil), buffer[:n]...)
			if sendErr := stream.Send(&api.ProxyResponse{Payload: &api.ProxyResponse_Data{Data: chunk}}); sendErr != nil {
				return sendErr
			}
		}
		if err != nil {
			select {
			case input := <-inputErr:
				return input
			default:
			}
			if err == io.EOF {
				return nil
			}
			if ctxErr := stream.Context().Err(); ctxErr != nil {
				return status.FromContextError(ctxErr).Err()
			}
			return status.Error(codes.Unavailable, err.Error())
		}
	}
}

func relayInput(stream grpc.BidiStreamingServer[api.ProxyRequest, api.ProxyResponse], conn net.Conn) error {
	for {
		request, err := stream.Recv()
		if err == io.EOF {
			// Both supported connection types implement CloseWrite.
			halfClose := conn.(interface{ CloseWrite() error })
			if err := halfClose.CloseWrite(); err != nil && !errors.Is(err, net.ErrClosed) {
				return status.Error(codes.Unavailable, err.Error())
			}
			return nil
		}
		if err != nil {
			return err
		}
		data, ok := request.GetPayload().(*api.ProxyRequest_Data)
		if !ok || len(data.Data) > maxChunk {
			return status.Error(codes.InvalidArgument, "expected a relay chunk of at most 64 KiB")
		}
		if _, err := conn.Write(data.Data); err != nil {
			return status.Error(codes.Unavailable, err.Error())
		}
	}
}
