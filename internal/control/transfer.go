package control

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	streamWindow        = 4 << 20
	maxGuestStreamChunk = 64 << 10
	transferChunk       = 256 << 10
)

var p6TransferClient = func(s *server, ctx context.Context, name string) (guest.GuestServiceClient, func() error, error) {
	return s.machineGuestClient(ctx, name)
}

func (s *server) Transfer(stream grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse]) error {
	first, err := stream.Recv()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	start := first.GetStart()
	if start == nil || !path.IsAbs(start.GetPath()) || strings.ContainsRune(start.GetPath(), 0) ||
		start.GetMode() > 0o777 || (!start.GetUpload() && start.GetMode() != 0) {
		return status.Error(codes.InvalidArgument, "transfer requires a header with an absolute guest path and a valid upload mode")
	}
	var file *os.File
	if token := start.GetHostFdToken(); token != "" {
		var ok bool
		if s.fds != nil {
			file, ok = s.fds.Take(token)
		}
		if !ok {
			return status.Error(codes.FailedPrecondition, "host file token is unknown or expired")
		}
		defer file.Close()
	}
	client, cleanup, err := p6TransferClient(s, stream.Context(), start.GetMachine())
	if err != nil {
		return err
	}
	defer cleanup()
	transfer, err := client.Transfer(stream.Context())
	if err != nil {
		return err
	}
	header := &guest.TransferHeader{Path: start.GetPath(), Upload: start.GetUpload(), Mode: start.GetMode()}
	err = transfer.Send(&guest.TransferRequest{Payload: &guest.TransferRequest_Header{Header: header}})
	if err == nil && start.GetUpload() {
		if file != nil {
			err = sendFileToGuest(file, transfer.Send)
		} else {
			err = relayUpload(stream, transfer)
		}
	}
	if errors.Is(err, io.EOF) {
		_, err = transfer.Recv()
		if err == nil || errors.Is(err, io.EOF) {
			return status.Error(codes.Internal, "guest closed the transfer before the host finished sending")
		}
	}
	if err != nil {
		return err
	}
	if err := transfer.CloseSend(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if file != nil {
		return writeGuestToFile(transfer.Recv, file, start.GetUpload())
	}
	for {
		response, err := transfer.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		data, ok := response.GetPayload().(*guest.TransferResponse_Data)
		if !ok || start.GetUpload() || len(data.Data) > transferChunk {
			return status.Error(codes.Internal, "unexpected guest transfer response")
		}
		if err := stream.Send(&api.TransferResponse{Data: data.Data}); err != nil {
			return err
		}
	}
}

func sendFileToGuest(r io.Reader, send func(*guest.TransferRequest) error) error {
	buf := make([]byte, transferChunk)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			// gRPC serializes the message before Send returns, so buf is reusable.
			if sendErr := send(&guest.TransferRequest{Payload: &guest.TransferRequest_Data{Data: buf[:n]}}); sendErr != nil {
				return sendErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func writeGuestToFile(recv func() (*guest.TransferResponse, error), w io.Writer, upload bool) error {
	for {
		response, err := recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		data, ok := response.GetPayload().(*guest.TransferResponse_Data)
		if !ok || upload || len(data.Data) > transferChunk {
			return status.Error(codes.Internal, "unexpected guest transfer response")
		}
		n, err := w.Write(data.Data)
		if err != nil {
			return err
		}
		if n != len(data.Data) {
			return io.ErrShortWrite
		}
	}
}

func relayUpload(source grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse], target grpc.BidiStreamingClient[guest.TransferRequest, guest.TransferResponse]) error {
	for {
		message, err := source.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		data, ok := message.GetPayload().(*api.TransferRequest_Data)
		if !ok || len(data.Data) > transferChunk {
			return status.Error(codes.InvalidArgument, "expected a file chunk of at most 256 KiB")
		}
		err = target.Send(&guest.TransferRequest{Payload: &guest.TransferRequest_Data{Data: data.Data}})
		if err != nil {
			return err
		}
	}
}
