package guest

import (
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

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
		return a.uploadFile(stream, header)
	}
	return downloadFile(stream, header.GetPath())
}

func (a *Agent) uploadFile(stream grpc.BidiStreamingServer[api.TransferRequest, api.TransferResponse], header *api.TransferHeader) error {
	directory := filepath.Dir(header.GetPath())
	target, err := os.CreateTemp(directory, ".mach-transfer-*")
	if err != nil {
		return transferError(err)
	}
	defer os.Remove(target.Name())
	defer target.Close()
	writer := newChunkWriter(target, 4)
	for {
		if err := writer.Err(); err != nil {
			return transferError(err)
		}
		request, err := stream.Recv()
		if err == io.EOF {
			if err := writer.Close(); err != nil {
				return transferError(err)
			}
			break
		}
		if err != nil {
			writer.Cancel()
			return err
		}
		data, ok := request.GetPayload().(*api.TransferRequest_Data)
		if !ok || len(data.Data) > transferChunk {
			writer.Cancel()
			return status.Error(codes.InvalidArgument, "expected a file chunk of at most 256 KiB")
		}
		// GenericServerStream.Recv allocates a fresh request, so this slice remains
		// valid while the next Recv overlaps its disk write.
		if err := writer.Write(data.Data); err != nil {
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
	if err := a.chownUpload(target); err != nil {
		return err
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
	buffer := make([]byte, transferChunk)
	for {
		n, err := file.Read(buffer)
		if n > 0 {
			// Send serializes the message before returning, so the buffer is reusable.
			if sendErr := stream.Send(&api.TransferResponse{Payload: &api.TransferResponse_Data{Data: buffer[:n]}}); sendErr != nil {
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

// chownUpload hands the file to the portal user when the agent runs as root,
// so that guest commands can read what was just uploaded.
func (a *Agent) chownUpload(file *os.File) error {
	if a.defaultUser == "" || os.Geteuid() != 0 {
		return nil
	}
	identity, err := user.Lookup(a.defaultUser)
	if err != nil {
		return status.Errorf(codes.NotFound, "guest user %q: %v", a.defaultUser, err)
	}
	uid, uidErr := strconv.Atoi(identity.Uid)
	gid, gidErr := strconv.Atoi(identity.Gid)
	if uidErr != nil || gidErr != nil {
		return status.Errorf(codes.FailedPrecondition, "guest user %q has a non-numeric id", a.defaultUser)
	}
	if err := file.Chown(uid, gid); err != nil {
		return transferError(err)
	}
	return nil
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
