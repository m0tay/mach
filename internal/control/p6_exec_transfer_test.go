package control

import (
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

func TestP6OpenGuestExec(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		clientErr, sendErr, recvErr error
		wantErr                     bool
	}{
		{"client", errors.New("client"), nil, nil, true},
		{"send", nil, errors.New("send"), nil, true},
		{"send-eof", nil, io.EOF, errors.New("recv"), true},
		{"ok", nil, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &p6GuestExecStream{sendErr: tc.sendErr, recvErr: tc.recvErr}
			client := &p6GuestClient{exec: stream, execErr: tc.clientErr}
			got, err := openGuestExec(t.Context(), client, &guest.ExecStart{Arguments: []string{"true"}})
			if (err != nil) != tc.wantErr || (!tc.wantErr && got != stream) {
				t.Fatalf("stream=%v err=%v", got, err)
			}
		})
	}
}

func TestP6ExecEndToEndBranches(t *testing.T) {
	old := p6ExecClient
	t.Cleanup(func() { p6ExecClient = old })
	for _, tc := range []struct {
		name       string
		responses  []*guest.ExecResponse
		recvErr    error
		sendErr    error
		cleanupErr error
		wantCode   codes.Code
	}{
		{"responses", []*guest.ExecResponse{{Payload: &guest.ExecResponse_Stdout{Stdout: []byte("out")}}, {Payload: &guest.ExecResponse_Stderr{Stderr: []byte("err")}}, {Payload: &guest.ExecResponse_Error{Error: "x"}}, {Payload: &guest.ExecResponse_ExitCode{ExitCode: 7}}}, nil, nil, nil, codes.OK},
		{"guest-eof", nil, io.EOF, nil, nil, codes.Internal},
		{"guest-error", nil, errors.New("guest"), nil, nil, codes.Unknown},
		{"send-error", []*guest.ExecResponse{{Payload: &guest.ExecResponse_Stdout{Stdout: []byte("out")}}}, nil, errors.New("host send"), nil, codes.Internal},
		{"cleanup-error", []*guest.ExecResponse{{Payload: &guest.ExecResponse_ExitCode{ExitCode: 0}}}, nil, nil, errors.New("close"), codes.Internal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &p6ExecServer{requests: []*api.ExecRequest{{Payload: &api.ExecRequest_Start{Start: &api.ExecStart{Arguments: []string{"true"}}}}}}
			guestStream := &p6GuestExecStream{responses: tc.responses, recvErr: tc.recvErr}
			p6ExecClient = func(*server, context.Context, *api.ExecStart) (guest.GuestServiceClient, func() error, error) {
				return &p6GuestClient{exec: guestStream}, func() error { return tc.cleanupErr }, nil
			}
			err := (&server{}).Exec(stream)
			if status.Code(err) != tc.wantCode {
				t.Fatalf("error=%v code=%v want=%v", err, status.Code(err), tc.wantCode)
			}
		})
	}
}

func TestP6GuestHealthHelpers(t *testing.T) {
	client := &p6GuestClient{health: &guest.HealthResponse{MachineId: "m", IpAddresses: []string{"192.0.2.1"}}}
	if got := pollGuestIP(t.Context(), client, "m", 1); got != "192.0.2.1" {
		t.Fatalf("ip=%q", got)
	}
	if _, err := probeGuest(t.Context(), &p6GuestClient{healthErr: errors.New("down")}, "m"); status.Code(err) != codes.Unavailable {
		t.Fatalf("probe error=%v", err)
	}
	if _, err := probeGuest(t.Context(), client, "other"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("identity error=%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := pollGuestIP(ctx, &p6GuestClient{healthErr: errors.New("down")}, "m", 1); got != "" {
		t.Fatalf("canceled ip=%q", got)
	}
	if got := pollGuestIP(t.Context(), &p6GuestClient{health: &guest.HealthResponse{MachineId: "other"}}, "m", 1); got != "" {
		t.Fatalf("precondition ip=%q", got)
	}
}

func TestP6WorkerClientBookkeeping(t *testing.T) {
	s := &server{root: t.TempDir(), workers: workerRegistry{byID: map[string]*managedWorker{}}}
	if _, _, err := s.machineGuestClientMode(t.Context(), "missing", false); err == nil {
		t.Fatal("missing machine accepted")
	}
	if _, _, err := s.runningMachineGuestClient(t.Context(), "missing"); err == nil {
		t.Fatal("missing running machine accepted")
	}
	if got := s.probeWorkerIP("missing"); got != "" {
		t.Fatalf("missing ip=%q", got)
	}
	s.workers.byID["id"] = &managedWorker{ready: true}
	if got, ok := s.cachedGuestClient("id"); ok || got != nil {
		t.Fatal("unready worker was cached")
	}
	if got, ok := s.cacheGuestConn("id", nil); !ok || got != nil {
		t.Fatal("ready connection was not accepted")
	}
	if _, ok := s.cachedGuestClient("nope"); ok {
		t.Fatal("missing worker cached")
	}
}

func TestP6WaitForWorkerStops(t *testing.T) {
	worker := &managedWorker{done: make(chan struct{}), logPath: "worker.log"}
	close(worker.done)
	if err := (&server{}).waitForWorker(t.Context(), &p6GuestClient{}, worker, &api.Machine{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("wait error=%v", err)
	}
	worker.agentStartupTimedOut = true
	if err := (&server{}).waitForWorker(t.Context(), &p6GuestClient{}, worker, &api.Machine{}); !errors.Is(err, errAgentStartupTimeout) {
		t.Fatalf("timeout error=%v", err)
	}
}

func TestP6TransferEndToEnd(t *testing.T) {
	old := p6TransferClient
	t.Cleanup(func() { p6TransferClient = old })
	for _, tc := range []struct {
		name           string
		upload         bool
		guestResponses []*guest.TransferResponse
		hostRequests   []*api.TransferRequest
		want           string
		wantCode       codes.Code
	}{
		{"download", false, []*guest.TransferResponse{{Payload: &guest.TransferResponse_Data{Data: []byte("abc")}}}, nil, "abc", codes.OK},
		{"upload", true, nil, []*api.TransferRequest{{Payload: &api.TransferRequest_Data{Data: []byte("abc")}}}, "abc", codes.OK},
		{"bad-response", false, []*guest.TransferResponse{{Payload: &guest.TransferResponse_Error{Error: "bad"}}}, nil, "", codes.Internal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs := &p6GuestTransferStream{responses: tc.guestResponses}
			p6TransferClient = func(*server, context.Context, string) (guest.GuestServiceClient, func() error, error) {
				return &p6GuestClient{transfer: gs}, func() error { return nil }, nil
			}
			requests := []*api.TransferRequest{{Payload: &api.TransferRequest_Start{Start: &api.TransferStart{Path: "/tmp/x", Upload: tc.upload}}}}
			requests = append(requests, tc.hostRequests...)
			err := (&server{}).Transfer(&p6TransferServer{requests: requests})
			if status.Code(err) != tc.wantCode {
				t.Fatalf("error=%v code=%v", err, status.Code(err))
			}
			if got := string(gs.data); got != tc.want && tc.upload {
				t.Fatalf("uploaded=%q", got)
			}
		})
	}
}

func TestP6TransferErrors(t *testing.T) {
	for _, start := range []*api.TransferStart{nil, &api.TransferStart{Path: "relative"}, &api.TransferStart{Path: "/tmp/x", Mode: 0o1000}, &api.TransferStart{Path: "/tmp/x", Upload: false, Mode: 1}, &api.TransferStart{Path: "/tmp/\x00"}} {
		err := (&server{}).Transfer(&p6TransferServer{requests: []*api.TransferRequest{{Payload: &api.TransferRequest_Start{Start: start}}}})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("start=%v err=%v", start, err)
		}
	}
	if err := (&server{}).Transfer(&p6TransferServer{recvErr: errors.New("recv")}); err == nil {
		t.Fatal("missing receive error")
	}
	if err := relayUpload(&p6TransferServer{requests: []*api.TransferRequest{{Payload: &api.TransferRequest_Data{Data: make([]byte, transferChunk+1)}}}}, &p6GuestTransferStream{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("chunk error=%v", err)
	}
}

type p6GuestClient struct {
	guest.GuestServiceClient
	exec                            grpc.BidiStreamingClient[guest.ExecRequest, guest.ExecResponse]
	execErr, healthErr, transferErr error
	health                          *guest.HealthResponse
	transfer                        grpc.BidiStreamingClient[guest.TransferRequest, guest.TransferResponse]
}

func (c *p6GuestClient) Exec(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[guest.ExecRequest, guest.ExecResponse], error) {
	return c.exec, c.execErr
}
func (c *p6GuestClient) Health(context.Context, *guest.HealthRequest, ...grpc.CallOption) (*guest.HealthResponse, error) {
	if c.healthErr != nil {
		return nil, c.healthErr
	}
	return c.health, nil
}
func (c *p6GuestClient) Transfer(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[guest.TransferRequest, guest.TransferResponse], error) {
	if c.transferErr != nil {
		return nil, c.transferErr
	}
	return c.transfer, nil
}

type p6GuestExecStream struct {
	grpc.ClientStream
	responses        []*guest.ExecResponse
	recvErr, sendErr error
}

func (s *p6GuestExecStream) Send(*guest.ExecRequest) error { return s.sendErr }
func (s *p6GuestExecStream) Recv() (*guest.ExecResponse, error) {
	if len(s.responses) > 0 {
		r := s.responses[0]
		s.responses = s.responses[1:]
		return r, nil
	}
	if s.recvErr != nil {
		e := s.recvErr
		s.recvErr = nil
		return nil, e
	}
	return nil, io.EOF
}
func (s *p6GuestExecStream) CloseSend() error { return nil }

type p6GuestTransferStream struct {
	grpc.ClientStream
	responses []*guest.TransferResponse
	data      []byte
	closeErr  error
}

func (s *p6GuestTransferStream) Send(r *guest.TransferRequest) error {
	if d := r.GetData(); len(d) > 0 {
		s.data = append(s.data, d...)
	}
	return nil
}
func (s *p6GuestTransferStream) Recv() (*guest.TransferResponse, error) {
	if len(s.responses) > 0 {
		r := s.responses[0]
		s.responses = s.responses[1:]
		return r, nil
	}
	return nil, io.EOF
}
func (s *p6GuestTransferStream) CloseSend() error { return s.closeErr }

type p6ExecServer struct {
	grpc.ServerStream
	requests []*api.ExecRequest
	sent     []*api.ExecResponse
}

func (s *p6ExecServer) Context() context.Context { return context.Background() }
func (s *p6ExecServer) Recv() (*api.ExecRequest, error) {
	if len(s.requests) == 0 {
		return nil, io.EOF
	}
	r := s.requests[0]
	s.requests = s.requests[1:]
	return r, nil
}
func (s *p6ExecServer) Send(r *api.ExecResponse) error { s.sent = append(s.sent, r); return nil }

type p6TransferServer struct {
	grpc.ServerStream
	requests []*api.TransferRequest
	recvErr  error
	sent     []*api.TransferResponse
}

func (s *p6TransferServer) Context() context.Context { return context.Background() }
func (s *p6TransferServer) Recv() (*api.TransferRequest, error) {
	if s.recvErr != nil {
		e := s.recvErr
		s.recvErr = nil
		return nil, e
	}
	if len(s.requests) == 0 {
		return nil, io.EOF
	}
	r := s.requests[0]
	s.requests = s.requests[1:]
	return r, nil
}
func (s *p6TransferServer) Send(r *api.TransferResponse) error {
	s.sent = append(s.sent, r)
	return nil
}
