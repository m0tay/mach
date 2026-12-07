package guest

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestGuestTransfer(t *testing.T) {
	ctx, client := testAgent(t)
	path := filepath.Join(t.TempDir(), "fixture")
	want := bytes.Repeat([]byte{0xaa}, maxChunk+21)
	header := &api.TransferRequest{Payload: &api.TransferRequest_Header{Header: &api.TransferHeader{
		Path: path, Mode: 0o640, Upload: true,
	}}}
	up, err := client.Transfer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := up.Send(header); err != nil {
		t.Fatal(err)
	}
	for chunk := range slices.Chunk(want, maxChunk) {
		if err := up.Send(&api.TransferRequest{Payload: &api.TransferRequest_Data{Data: chunk}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := up.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := up.Recv(); err != io.EOF {
		t.Fatalf("upload completion: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("uploaded file mode: %v, %v", info, err)
	}

	invalid, err := client.Transfer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := invalid.Send(header); err != nil {
		t.Fatal(err)
	}
	// Upload chunks are capped at transferChunk (256 KiB), not the 64 KiB
	// exec/proxy maxChunk; a maxChunk+1 chunk is valid and would just wait.
	if err := invalid.Send(&api.TransferRequest{Payload: &api.TransferRequest_Data{Data: make([]byte, transferChunk+1)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := invalid.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid upload: %v", err)
	}

	down, err := client.Transfer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := down.Send(&api.TransferRequest{Payload: &api.TransferRequest_Header{Header: &api.TransferHeader{Path: path}}}); err != nil {
		t.Fatal(err)
	}
	if err := down.CloseSend(); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for {
		message, err := down.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(message.GetData()) > transferChunk {
			t.Fatalf("oversized response: %d", len(message.GetData()))
		}
		got = append(got, message.GetData()...)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("download length %d, want %d", len(got), len(want))
	}
	if items, err := os.ReadDir(filepath.Dir(path)); err != nil || len(items) != 1 {
		t.Fatalf("unexpected transfer artifacts: %v, %v", items, err)
	}
}

func TestGuestProxyHalfClose(t *testing.T) {
	ctx, client := testAgent(t)
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	serverErr := make(chan error, 1)
	go func() {
		conn, err := tcp.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		deadline, _ := ctx.Deadline()
		conn.SetDeadline(deadline)
		data, err := io.ReadAll(io.LimitReader(conn, maxChunk))
		if err == nil {
			_, err = conn.Write(append([]byte("reply:"), data...))
		}
		serverErr <- err
	}()

	stream, err := client.Proxy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	open := &api.ProxyRequest{Payload: &api.ProxyRequest_Open{Open: &api.ProxyOpen{
		Network: "tcp", Address: tcp.Addr().String(),
	}}}
	if err := stream.Send(open); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&api.ProxyRequest{Payload: &api.ProxyRequest_Data{Data: []byte("request")}}); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	var result []byte
	for {
		message, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		result = append(result, message.GetData()...)
	}
	if err := <-serverErr; err != nil || string(result) != "reply:request" {
		t.Fatalf("relay %q, %v", result, err)
	}
}
