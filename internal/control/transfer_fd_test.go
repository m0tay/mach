package control

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSendFileToGuestChunksAndEndsAtEOF(t *testing.T) {
	input := bytes.Repeat([]byte("x"), transferChunk+1)
	var requests []*guest.TransferRequest
	err := sendFileToGuest(bytes.NewReader(input), func(request *guest.TransferRequest) error {
		requests = append(requests, request)
		return nil
	})
	if err != nil {
		t.Fatalf("sendFileToGuest: %v", err)
	}
	if len(requests) != 2 || len(requests[0].GetData()) != transferChunk || len(requests[1].GetData()) != 1 {
		t.Fatalf("chunk lengths = %d, %d, want %d, 1", len(requests[0].GetData()), len(requests[1].GetData()), transferChunk)
	}
	if got := append(requests[0].GetData(), requests[1].GetData()...); !bytes.Equal(got, input) {
		t.Fatal("sent data differs from input")
	}
}

func TestWriteGuestToFile(t *testing.T) {
	responses := []*guest.TransferResponse{
		{Payload: &guest.TransferResponse_Data{Data: []byte("first")}},
		{Payload: &guest.TransferResponse_Data{Data: []byte("second")}},
	}
	var output bytes.Buffer
	if err := writeGuestToFile(responseReceiver(responses), &output, false); err != nil {
		t.Fatalf("writeGuestToFile: %v", err)
	}
	if got, want := output.String(), "firstsecond"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestWriteGuestToFileRejectsShortWriteAndUnexpectedResponse(t *testing.T) {
	short := shortWriter{}
	err := writeGuestToFile(responseReceiver([]*guest.TransferResponse{{Payload: &guest.TransferResponse_Data{Data: []byte("data")}}}), short, false)
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short write error = %v, want io.ErrShortWrite", err)
	}
	err = writeGuestToFile(responseReceiver([]*guest.TransferResponse{{Payload: &guest.TransferResponse_Error{Error: "nope"}}}), io.Discard, false)
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "unexpected guest transfer response" {
		t.Fatalf("unexpected response error = %v", err)
	}
}

func TestTransferRejectsUnknownHostFileToken(t *testing.T) {
	stream := &transferTestStream{requests: []*api.TransferRequest{{Payload: &api.TransferRequest_Start{Start: &api.TransferStart{
		Path: "/tmp/file", Upload: true, HostFdToken: "unknown",
	}}}}}
	err := (&server{}).Transfer(stream)
	if status.Code(err) != codes.FailedPrecondition || status.Convert(err).Message() != "host file token is unknown or expired" {
		t.Fatalf("Transfer error = %v", err)
	}
}

func responseReceiver(responses []*guest.TransferResponse) func() (*guest.TransferResponse, error) {
	return func() (*guest.TransferResponse, error) {
		if len(responses) == 0 {
			return nil, io.EOF
		}
		response := responses[0]
		responses = responses[1:]
		return response, nil
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	return len(p) - 1, nil
}

type transferTestStream struct {
	grpc.ServerStream
	requests []*api.TransferRequest
}

func (s *transferTestStream) Context() context.Context {
	return context.Background()
}

func (s *transferTestStream) Recv() (*api.TransferRequest, error) {
	if len(s.requests) == 0 {
		return nil, io.EOF
	}
	request := s.requests[0]
	s.requests = s.requests[1:]
	return request, nil
}

func (s *transferTestStream) Send(*api.TransferResponse) error {
	return nil
}
