package control

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestU6WorkerDiskAndRegistryStates(t *testing.T) {
	dir := t.TempDir()
	const id = "u6-machine"
	for _, test := range []struct {
		name string
		mark string
		want bool
		code codes.Code
	}{
		{"missing", "", false, codes.OK},
		{"matching", id, true, codes.OK},
		{"mismatch", "other", false, codes.Unknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			marker := filepath.Join(dir, managedDiskMarker)
			_ = os.Remove(marker)
			if test.mark != "" {
				if err := os.WriteFile(marker, []byte(test.mark), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := isManagedDisk(dir, id)
			if got != test.want || (test.code == codes.Unknown) != (err != nil) {
				t.Fatalf("managed=%v err=%v", got, err)
			}
		})
	}
	r := &workerRegistry{byID: map[string]*managedWorker{}}
	w := &managedWorker{ready: true, ipAddress: "192.0.2.1"}
	r.byID[id] = w
	for _, test := range []struct {
		name, wantState, wantIP string
		stopping                bool
	}{
		{"ready", "running", "192.0.2.1", false},
		{"stopping", "stopping", "192.0.2.1", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			w.stopping = test.stopping
			state, ip := r.snapshot(id)
			if state != test.wantState || ip != test.wantIP {
				t.Fatalf("snapshot=%q,%q", state, ip)
			}
		})
	}
	if r.state("missing") != "unknown" {
		t.Fatal("missing worker was not unknown")
	}
	w.stopping = false
	w.ipAddress = ""
	if !r.setIPAddress(id, w, "192.0.2.2") || r.setIPAddress(id, w, "192.0.2.3") {
		t.Fatal("address update policy failed")
	}
	if r.setIPAddress("missing", w, "192.0.2.4") {
		t.Fatal("stale worker updated address")
	}
}

func TestU6WorkerReadyAndWaitBranches(t *testing.T) {
	const id = "u6-ready"
	var released int
	s := &server{workers: workerRegistry{byID: map[string]*managedWorker{id: {directory: t.TempDir(), bootRelease: func() { released++ }}}}}
	w := s.workers.byID[id]
	if err := s.workerReady(id, "fixture", w, "192.0.2.8"); err != nil {
		t.Fatal(err)
	}
	if !w.ready || w.ipAddress != "192.0.2.8" || released != 1 {
		t.Fatalf("ready=%v ip=%q released=%d", w.ready, w.ipAddress, released)
	}
	if err := s.workerReady(id, "fixture", w, "192.0.2.9"); err != nil {
		t.Fatal(err)
	}
	if w.ipAddress != "192.0.2.8" {
		t.Fatal("ready worker was overwritten")
	}
	ready := &managedWorker{readyDone: make(chan struct{}), done: make(chan struct{})}
	close(ready.readyDone)
	if err := waitWorkerReady(t.Context(), ready); err != nil {
		t.Fatal(err)
	}
	exited := &managedWorker{readyDone: make(chan struct{}), done: make(chan struct{})}
	close(exited.done)
	if err := waitWorkerReady(t.Context(), exited); status.Code(err) != codes.Unavailable {
		t.Fatalf("exit error=%v", err)
	}
	timed := &managedWorker{readyDone: make(chan struct{}), done: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitWorkerReady(ctx, timed); status.Code(err) != codes.Canceled {
		t.Fatalf("cancel error=%v", err)
	}
}

func TestU6ExecValidationAndRelay(t *testing.T) {
	s := &server{}
	for _, start := range []*api.ExecStart{{EphemeralDistro: "debian", Machine: "vm", Arguments: []string{"true"}}, {EphemeralDistro: "debian"}} {
		_, _, err := s.execClient(t.Context(), start)
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("start=%v error=%v", start, err)
		}
	}
	if err := s.Exec(&u6ExecServer{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing exec start error=%v", err)
	}
	stream := &u6ExecServer{requests: []*api.ExecRequest{{Payload: &api.ExecRequest_Stdin{Stdin: []byte("in")}}, {Payload: &api.ExecRequest_Resize{Resize: &api.TerminalResize{Rows: 2, Columns: 3}}}, {Payload: &api.ExecRequest_Signal{Signal: api.ExecSignal_EXEC_SIGNAL_TERMINATE}}, {Payload: &api.ExecRequest_StdinEof{StdinEof: true}}}}
	target := &u6GuestStream{}
	if err := relayExecInput(stream, target); err != nil {
		t.Fatal(err)
	}
	if len(target.requests) != 4 || target.requests[1].GetResize().GetRows() != 2 || target.requests[2].GetSignal() != guest.ExecSignal_EXEC_SIGNAL_TERMINATE {
		t.Fatalf("relayed requests=%v", target.requests)
	}
	stream.requests = nil
	if err := relayExecInput(stream, target); err != nil {
		t.Fatal(err)
	}
	bad := &u6ExecServer{requests: []*api.ExecRequest{{}}}
	if status.Code(relayExecInput(bad, target)) != codes.InvalidArgument {
		t.Fatal("invalid exec input accepted")
	}
}

func TestU6TransferValidationAndErrors(t *testing.T) {
	for _, start := range []*api.TransferStart{{Path: "relative"}, {Path: "/tmp/x", Mode: 0o1000}, {Path: "/tmp/x", Upload: false, Mode: 0o600}} {
		err := (&server{}).Transfer(&u6TransferServer{requests: []*api.TransferRequest{{Payload: &api.TransferRequest_Start{Start: start}}}})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("start=%v error=%v", start, err)
		}
	}
	if err := sendFileToGuest(bytes.NewReader([]byte("data")), func(*guest.TransferRequest) error { return errors.New("send failed") }); err == nil {
		t.Fatal("send error lost")
	}
	if err := sendFileToGuest(u6Reader{}, func(*guest.TransferRequest) error { return nil }); err == nil {
		t.Fatal("reader error lost")
	}
	if err := writeGuestToFile(func() (*guest.TransferResponse, error) { return nil, errors.New("recv failed") }, io.Discard, false); err == nil {
		t.Fatal("recv error lost")
	}
	if err := relayUpload(&u6TransferServer{requests: []*api.TransferRequest{{}}}, &u6GuestTransferStream{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad upload error=%v", err)
	}
}

type u6Reader struct{}

func (u6Reader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

type u6ExecServer struct {
	grpc.ServerStream
	requests []*api.ExecRequest
}

func (s *u6ExecServer) Context() context.Context { return context.Background() }
func (s *u6ExecServer) Recv() (*api.ExecRequest, error) {
	if len(s.requests) == 0 {
		return nil, io.EOF
	}
	r := s.requests[0]
	s.requests = s.requests[1:]
	return r, nil
}
func (s *u6ExecServer) Send(*api.ExecResponse) error { return nil }

type u6TransferServer struct {
	grpc.ServerStream
	requests []*api.TransferRequest
}

func (s *u6TransferServer) Context() context.Context { return context.Background() }
func (s *u6TransferServer) Recv() (*api.TransferRequest, error) {
	if len(s.requests) == 0 {
		return nil, io.EOF
	}
	r := s.requests[0]
	s.requests = s.requests[1:]
	return r, nil
}
func (s *u6TransferServer) Send(*api.TransferResponse) error { return nil }

type u6GuestStream struct {
	grpc.ClientStream
	requests []*guest.ExecRequest
}

func (s *u6GuestStream) Send(r *guest.ExecRequest) error {
	s.requests = append(s.requests, r)
	return nil
}
func (s *u6GuestStream) Recv() (*guest.ExecResponse, error) { return nil, io.EOF }
func (s *u6GuestStream) CloseSend() error                   { return nil }

type u6GuestTransferStream struct{ grpc.ClientStream }

func (s *u6GuestTransferStream) Send(*guest.TransferRequest) error      { return nil }
func (s *u6GuestTransferStream) Recv() (*guest.TransferResponse, error) { return nil, io.EOF }
func (s *u6GuestTransferStream) CloseSend() error                       { return nil }
