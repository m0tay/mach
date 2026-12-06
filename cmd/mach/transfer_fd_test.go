package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type transferTestServer struct {
	api.UnimplementedMachineServiceServer
	transfer func(api.MachineService_TransferServer) error
}

func (s transferTestServer) Transfer(stream api.MachineService_TransferServer) error {
	return s.transfer(stream)
}

func transferTestClient(t *testing.T, handler func(api.MachineService_TransferServer) error) api.MachineServiceClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	api.RegisterMachineServiceServer(server, transferTestServer{transfer: handler})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	conn, err := grpc.DialContext(t.Context(), "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return api.NewMachineServiceClient(conn)
}

func TestTransferGuestFileHostFDTokenUploadSendsOnlyStart(t *testing.T) {
	serverErr := make(chan error, 1)
	client := transferTestClient(t, func(stream api.MachineService_TransferServer) error {
		defer close(serverErr)
		request, err := stream.Recv()
		if err != nil {
			serverErr <- err
			return err
		}
		if request.GetStart().GetHostFdToken() != "token" {
			serverErr <- errors.New("host fd token missing")
		}
		if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
			serverErr <- errors.New("host-file upload sent data")
		}
		return nil
	})

	err := transferGuestFile(t.Context(), client, &api.TransferStart{Upload: true, HostFdToken: "token"}, strings.NewReader("data"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for err := range serverErr {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestTransferGuestFileHostFDTokenDownloadRejectsData(t *testing.T) {
	client := transferTestClient(t, func(stream api.MachineService_TransferServer) error {
		if _, err := stream.Recv(); err != nil {
			return err
		}
		return stream.Send(&api.TransferResponse{Data: []byte("data")})
	})

	err := transferGuestFile(t.Context(), client, &api.TransferStart{HostFdToken: "token"}, strings.NewReader(""), io.Discard)
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "unexpected data for a host-file transfer" {
		t.Fatalf("transfer error = %v, want internal unexpected-data error", err)
	}
}

func TestHostFileFor(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "transfer")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if got := hostFileFor(true, file, io.Discard); got != file {
		t.Fatalf("upload regular file = %v, want %v", got, file)
	}
	if got := hostFileFor(false, strings.NewReader("data"), file); got != file {
		t.Fatalf("download regular file = %v, want %v", got, file)
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	if got := hostFileFor(true, read, io.Discard); got != nil {
		t.Fatalf("pipe = %v, want nil", got)
	}
	if got := hostFileFor(true, strings.NewReader("data"), io.Discard); got != nil {
		t.Fatalf("reader = %v, want nil", got)
	}
}
