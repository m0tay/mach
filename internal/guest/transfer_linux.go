package guest

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (a *Agent) Transfer(stream grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse]) error {
	select {
	case a.transfers <- struct{}{}:
		defer func() { <-a.transfers }()
	default:
		return status.Error(codes.ResourceExhausted, "guest transfer limit reached")
	}
	first, err := stream.Recv()
	if err == io.EOF {
		return status.Error(codes.InvalidArgument, "missing transfer header")
	}
	if err != nil {
		return err
	}
	header := first.GetHeader()
	if header == nil || !filepath.IsAbs(header.GetPath()) || header.GetMode() > 0o777 {
		return status.Error(codes.InvalidArgument, "transfer requires an absolute path and a valid file mode")
	}
	if header.GetUpload() {
		return uploadFile(stream, header)
	}
	return downloadFile(stream, header.GetPath())
}

func uploadFile(stream grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse], header *api.TransferHeader) error {
	directory := filepath.Dir(header.GetPath())
	target, err := os.CreateTemp(directory, ".mach-transfer-*")
	if err != nil {
		return transferError(err)
	}
	defer os.Remove(target.Name())
	defer target.Close()
	for {
		request, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		data, ok := request.GetPayload().(*api.TransferRequest_Data)
		if !ok || len(data.Data) > maxChunk {
			return status.Error(codes.InvalidArgument, "expected a file chunk of at most 64 KiB")
		}
		if _, err := target.Write(data.Data); err != nil {
			return transferError(err)
		}
	}
	mode := os.FileMode(header.GetMode())
	if mode == 0 {
		mode = 0o600
	}
	if err := target.Chmod(mode); err != nil {
		return transferError(err)
	}
	if err := target.Sync(); err != nil {
		return transferError(err)
	}
	if err := target.Close(); err != nil {
		return transferError(err)
	}
	if err := stream.Context().Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	if err := os.Rename(target.Name(), header.GetPath()); err != nil {
		return transferError(err)
	}
	parent, err := os.Open(directory)
	if err != nil {
		return transferError(err)
	}
	defer parent.Close()
	if err := parent.Sync(); err != nil {
		return transferError(err)
	}
	return nil
}

func downloadFile(stream grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse], path string) error {
	// Opening with O_NONBLOCK avoids waiting on a FIFO before rejecting it.
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return transferError(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return transferError(err)
	}
	if !info.Mode().IsRegular() {
		return status.Error(codes.InvalidArgument, "transfer source must be a regular file")
	}
	buffer := make([]byte, maxChunk)
	for {
		n, err := file.Read(buffer)
		if n > 0 {
			chunk := append([]byte(nil), buffer[:n]...)
			if sendErr := stream.Send(&api.TransferResponse{Payload: &api.TransferResponse_Data{Data: chunk}}); sendErr != nil {
				return sendErr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return transferError(err)
		}
	}
}

func transferError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, os.ErrPermission):
		return status.Error(codes.PermissionDenied, err.Error())
	default:
		return status.Error(codes.FailedPrecondition, err.Error())
	}
}
