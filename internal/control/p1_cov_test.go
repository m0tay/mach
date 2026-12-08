package control

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func p1Hermetic(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MACH_HOME", filepath.Join(home, "mach"))
	t.Setenv("DOCKER_CONFIG", filepath.Join(home, "docker"))
	t.Setenv("KUBECONFIG", filepath.Join(home, "kube"))
}

func p1Machine(t *testing.T, s *server, name string) *api.Machine {
	t.Helper()
	image := filepath.Join(s.root, "p1.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: name, Image: image}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return got.GetMachine()
}

type p1HealthGuest struct {
	guest.UnimplementedGuestServiceServer
	id        string
	addresses []string
	healthErr error
}

func (g *p1HealthGuest) Health(context.Context, *guest.HealthRequest) (*guest.HealthResponse, error) {
	if g.healthErr != nil {
		return nil, g.healthErr
	}
	return &guest.HealthResponse{MachineId: g.id, IpAddresses: g.addresses}, nil
}

func p1GuestConn(t *testing.T, id string, addresses []string, healthErr error) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	guest.RegisterGuestServiceServer(rpc, &p1HealthGuest{id: id, addresses: addresses, healthErr: healthErr})
	go rpc.Serve(listener)
	t.Cleanup(func() {
		rpc.Stop()
		listener.Close()
	})
	conn, err := grpc.NewClient("passthrough:///p1-guest", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
		return listener.Dial()
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func p1WaitReady(t *testing.T, conn *grpc.ClientConn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for state := conn.GetState(); state != connectivity.Ready; {
		conn.Connect()
		if !conn.WaitForStateChange(ctx, state) {
			t.Fatalf("guest connection state = %s", conn.GetState())
		}
		state = conn.GetState()
	}
}

type p1ExecServer struct {
	grpc.ServerStream
	requests []*api.ExecRequest
	recvErr  error
	sendErr  error
}

func (s *p1ExecServer) Context() context.Context { return context.Background() }

func (s *p1ExecServer) Recv() (*api.ExecRequest, error) {
	if len(s.requests) != 0 {
		request := s.requests[0]
		s.requests = s.requests[1:]
		return request, nil
	}
	if s.recvErr != nil {
		err := s.recvErr
		s.recvErr = nil
		return nil, err
	}
	return nil, io.EOF
}

func (s *p1ExecServer) Send(*api.ExecResponse) error { return s.sendErr }

type p1ExecStream struct {
	grpc.ClientStream
	responses []*guest.ExecResponse
	sendErr   error
	recvErr   error
	closeErr  error
}

func (s *p1ExecStream) Send(*guest.ExecRequest) error { return s.sendErr }

func (s *p1ExecStream) Recv() (*guest.ExecResponse, error) {
	if len(s.responses) != 0 {
		response := s.responses[0]
		s.responses = s.responses[1:]
		return response, nil
	}
	if s.recvErr != nil {
		err := s.recvErr
		s.recvErr = nil
		return nil, err
	}
	return nil, io.EOF
}

func (s *p1ExecStream) CloseSend() error { return s.closeErr }

type p1GuestClient struct {
	guest.GuestServiceClient
	stream grpc.BidiStreamingClient[guest.ExecRequest, guest.ExecResponse]
	err    error
}

func (c *p1GuestClient) Exec(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[guest.ExecRequest, guest.ExecResponse], error) {
	return c.stream, c.err
}

type p1GuestInput struct {
	grpc.ClientStream
	sendErr  error
	closeErr error
}

func (s *p1GuestInput) Send(*guest.ExecRequest) error      { return s.sendErr }
func (s *p1GuestInput) Recv() (*guest.ExecResponse, error) { return nil, io.EOF }
func (s *p1GuestInput) CloseSend() error                   { return s.closeErr }

func TestP1ExecRelayErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		source     *p1ExecServer
		target     *p1GuestInput
		want       error
		wantStatus codes.Code
	}{
		{name: "receive", source: &p1ExecServer{recvErr: errors.New("receive")}, target: &p1GuestInput{}, want: errors.New("receive")},
		{name: "send", source: &p1ExecServer{requests: []*api.ExecRequest{{Payload: &api.ExecRequest_Stdin{Stdin: []byte("x")}}}}, target: &p1GuestInput{sendErr: errors.New("send")}, want: errors.New("send")},
		{name: "close", source: &p1ExecServer{}, target: &p1GuestInput{closeErr: errors.New("close")}, want: errors.New("close")},
		{name: "invalid", source: &p1ExecServer{requests: []*api.ExecRequest{{}}}, target: &p1GuestInput{}, wantStatus: codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := relayExecInput(tc.source, tc.target)
			if tc.wantStatus != codes.OK {
				if status.Code(err) != tc.wantStatus {
					t.Fatalf("error = %v, code = %v", err, status.Code(err))
				}
				return
			}
			if err == nil || err.Error() != tc.want.Error() {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestP1ExecReconnectAndOutputErrors(t *testing.T) {
	old := p6ExecClient
	t.Cleanup(func() { p6ExecClient = old })
	if got := status.Code((&server{}).Exec(&p1ExecServer{recvErr: errors.New("initial receive")})); got != codes.Unknown {
		t.Fatalf("initial receive code = %v", got)
	}

	for _, tc := range []struct {
		name              string
		first             *p1ExecStream
		second            *p1ExecStream
		firstClientError  error
		secondClientError error
		sendErr           error
		wantCode          codes.Code
		wantCalls         int
	}{
		{name: "reconnect", first: &p1ExecStream{sendErr: status.Error(codes.Unavailable, "dead")}, second: &p1ExecStream{responses: []*guest.ExecResponse{{Payload: &guest.ExecResponse_ExitCode{ExitCode: 0}}}}, wantCode: codes.OK, wantCalls: 2},
		{name: "reconnect-error", first: &p1ExecStream{sendErr: status.Error(codes.Unavailable, "dead")}, secondClientError: errors.New("reconnect"), wantCode: codes.Unknown, wantCalls: 2},
		{name: "client-error", firstClientError: errors.New("client"), wantCode: codes.Unknown, wantCalls: 1},
		{name: "open-error", first: &p1ExecStream{sendErr: errors.New("open")}, wantCode: codes.Unknown, wantCalls: 1},
		{name: "unknown-response", first: &p1ExecStream{responses: []*guest.ExecResponse{{}}}, wantCode: codes.Internal, wantCalls: 1},
		{name: "host-send", first: &p1ExecStream{responses: []*guest.ExecResponse{{Payload: &guest.ExecResponse_Stdout{Stdout: []byte("x")}}}}, sendErr: errors.New("host send"), wantCode: codes.Unknown, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p6ExecClient = func(*server, context.Context, *api.ExecStart) (guest.GuestServiceClient, func() error, error) {
				calls++
				if calls == 1 && tc.firstClientError != nil {
					return nil, nil, tc.firstClientError
				}
				if calls == 2 && tc.secondClientError != nil {
					return nil, func() error { return nil }, tc.secondClientError
				}
				stream := tc.first
				if calls == 2 {
					stream = tc.second
				}
				return &p1GuestClient{stream: stream}, func() error { return nil }, nil
			}
			stream := &p1ExecServer{
				requests: []*api.ExecRequest{{Payload: &api.ExecRequest_Start{Start: &api.ExecStart{Machine: "p1", Arguments: []string{"true"}}}}},
				sendErr:  tc.sendErr,
			}
			if got := status.Code((&server{}).Exec(stream)); got != tc.wantCode {
				t.Fatalf("code = %v, want %v", got, tc.wantCode)
			}
			if calls != tc.wantCalls {
				t.Fatalf("exec client calls = %d, want %d", calls, tc.wantCalls)
			}
		})
	}
}

func TestP1GuestConnectionReuseAndDrop(t *testing.T) {
	p1Hermetic(t)
	s := &server{root: t.TempDir(), workers: workerRegistry{byID: map[string]*managedWorker{}}}
	machine := p1Machine(t, s, "p1-cache")
	worker := &managedWorker{ready: true}
	s.workers.byID[machine.GetId()] = worker
	probeConn := p1GuestConn(t, machine.GetId(), []string{"192.0.2.21"}, nil)
	conn := p1GuestConn(t, machine.GetId(), []string{"192.0.2.21"}, nil)
	secondProbeConn := p1GuestConn(t, machine.GetId(), []string{"192.0.2.21"}, nil)
	oldConnect := connectGuestWorker
	t.Cleanup(func() { connectGuestWorker = oldConnect })
	connections := []*grpc.ClientConn{probeConn, conn, secondProbeConn}
	connectGuestWorker = func(string) (*grpc.ClientConn, error) {
		if len(connections) == 0 {
			return nil, errors.New("no more guest connections")
		}
		result := connections[0]
		connections = connections[1:]
		return result, nil
	}
	client, cleanup, err := s.runningMachineGuestClient(t.Context(), machine.GetName())
	if err != nil || client == nil || cleanup == nil || worker.guestConn != conn {
		t.Fatalf("first guest client = %v, cleanup=%v, cached=%v", err, cleanup != nil, worker.guestConn == conn)
	}
	p1WaitReady(t, conn)
	if _, ok := s.cachedGuestClient(machine.GetId()); !ok {
		t.Fatal("ready guest connection was not reused")
	}
	if _, _, err := s.runningMachineGuestClient(t.Context(), machine.GetName()); err != nil {
		t.Fatalf("cached guest client = %v", err)
	}

	replacement := p1GuestConn(t, machine.GetId(), []string{"192.0.2.22"}, nil)
	if _, err := guest.NewGuestServiceClient(replacement).Health(t.Context(), &guest.HealthRequest{}); err != nil {
		t.Fatal(err)
	}
	p1WaitReady(t, replacement)
	_ = conn.Close()
	if got, ok := s.cacheGuestConn(machine.GetId(), replacement); !ok || got != replacement {
		t.Fatalf("replacement cache = %v, %v", got, ok)
	}
	_ = replacement.Close()
	s.dropGuestConn(t.Context(), machine.GetName())
	if worker.guestConn != nil {
		t.Fatal("dead guest connection was retained")
	}
	if _, _, err := s.machineGuestClient(t.Context(), "missing"); status.Code(err) != codes.NotFound {
		t.Fatalf("missing machine = %v", err)
	}
}

func TestP1ProbeAndRefreshIP(t *testing.T) {
	oldConnect := connectGuestWorker
	t.Cleanup(func() { connectGuestWorker = oldConnect })
	root := t.TempDir()
	s := &server{root: root, workers: workerRegistry{byID: map[string]*managedWorker{}}}
	current := &managedWorker{ready: true}
	s.workers.byID["p1-ip"] = current
	first := p1GuestConn(t, "p1-ip", []string{"192.0.2.31"}, nil)
	second := p1GuestConn(t, "p1-ip", []string{"192.0.2.31"}, nil)
	third := p1GuestConn(t, "p1-late", []string{"192.0.2.32"}, nil)
	if _, err := guest.NewGuestServiceClient(third).Health(t.Context(), &guest.HealthRequest{}); err != nil {
		t.Fatalf("refresh fixture health = %v", err)
	}
	connections := []*grpc.ClientConn{first, second, third}
	connectGuestWorker = func(string) (*grpc.ClientConn, error) {
		if len(connections) == 0 {
			return nil, errors.New("no more guest connections")
		}
		conn := connections[0]
		connections = connections[1:]
		return conn, nil
	}
	if got := s.probeWorkerIP("p1-ip"); got != "192.0.2.31" || current.ipAddress != got {
		t.Fatalf("probe ip = %q, worker ip = %q", got, current.ipAddress)
	}
	if got := s.probeWorkerIP("p1-ip"); got != "192.0.2.31" {
		t.Fatalf("known probe ip = %q", got)
	}
	late := &managedWorker{ready: true, done: make(chan struct{})}
	s.workers.byID["p1-late"] = late
	s.refreshWorkerIP(late, "p1-late")
	if late.ipAddress != "192.0.2.32" {
		t.Fatalf("refreshed ip = %q", late.ipAddress)
	}
	noIP := p1GuestConn(t, "p1-empty", nil, nil)
	s.workers.byID["p1-empty"] = &managedWorker{ready: true}
	connections = []*grpc.ClientConn{noIP}
	if got := s.probeWorkerIP("p1-empty"); got != "" {
		t.Fatalf("empty probe ip = %q", got)
	}
}

func TestP1WorkerGuardsAndCleanup(t *testing.T) {
	p1Hermetic(t)
	machine := &api.Machine{Id: "p1-worker", Name: "p1-worker"}
	existing := &managedWorker{}
	s := &server{nativeWorkers: true, workers: workerRegistry{byID: map[string]*managedWorker{machine.GetId(): existing}}}
	got, err := s.startWorkerMode(t.Context(), machine, false)
	if err != nil || got != existing {
		t.Fatalf("existing worker = %v, %v", got, err)
	}
	existing.stopping = true
	if _, err := s.startWorkerRetry(t.Context(), machine); status.Code(err) != codes.Aborted {
		t.Fatalf("stopping worker = %v", err)
	}
	full := &server{nativeWorkers: true, workers: workerRegistry{byID: map[string]*managedWorker{}}}
	for i := 0; i < 32; i++ {
		full.workers.byID[string(rune('a'+i))] = &managedWorker{}
	}
	if _, err := full.startWorkerMode(t.Context(), machine, false); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("full registry = %v", err)
	}
	if _, err := (&server{}).startWorkerRetry(t.Context(), machine); status.Code(err) != codes.Unavailable {
		t.Fatalf("retry without native workers = %v", err)
	}
	if _, err := (&server{}).startProtectedLegacyWorkerRetry(t.Context(), &api.Machine{Id: "p1-system", Name: "mach-system", System: true}); status.Code(err) != codes.Unavailable {
		t.Fatalf("protected retry without native workers = %v", err)
	}

	released := 0
	stale := &managedWorker{done: make(chan struct{}), bootRelease: func() { released++ }, logPath: "p1.log"}
	finished := &server{workers: workerRegistry{byID: map[string]*managedWorker{}}}
	finished.finishWorker(t.Context(), stale, machine, errors.New("exit"), time.Now())
	select {
	case <-stale.done:
	default:
		t.Fatal("stale worker was not finished")
	}
	if released != 1 {
		t.Fatalf("boot release count = %d", released)
	}
	withConn := &managedWorker{done: make(chan struct{}), guestConn: p1GuestConn(t, machine.GetId(), nil, nil)}
	finished.finishWorker(t.Context(), withConn, machine, nil, time.Now())
	if withConn.guestConn != nil {
		t.Fatal("finished guest connection was retained")
	}

	active := &managedWorker{process: &os.Process{Pid: -1}}
	finished.workers.byID[machine.GetId()] = active
	finished.failLegacyBootstrap(active, machine, "bootstrap failed")
	if !active.stopping {
		t.Fatal("legacy bootstrap failure did not stop worker")
	}
	finished.failLegacyBootstrap(active, machine, "ignored")
	closed := &managedWorker{done: make(chan struct{})}
	close(closed.done)
	finished.bootstrapLegacyWorker(closed, machine, nil, legacy.LeaseBaseline{}, nil, guestIdentity{})

	if finished.workers.networkDegraded("missing") {
		t.Fatal("missing worker reported degraded network")
	}
	finished.workers.byID[machine.GetId()] = &managedWorker{networkDegraded: true}
	if !finished.workers.networkDegraded(machine.GetId()) {
		t.Fatal("degraded worker was not reported")
	}
}

func TestP1ReadinessAndStopBranches(t *testing.T) {
	const id = "p1-ready"
	released := 0
	fixtureWorker := &managedWorker{done: make(chan struct{}), readyDone: make(chan struct{}), bootRelease: func() { released++ }}
	if err := (&server{}).waitForWorker(t.Context(), workerHealthClient(t, &workerHealthFixture{machine: id}), fixtureWorker, &api.Machine{Id: id, Name: id}); err != nil {
		t.Fatal(err)
	}
	if !fixtureWorker.ready || released != 1 {
		t.Fatalf("fixture readiness = %v, releases = %d", fixtureWorker.ready, released)
	}
	timedOut := &managedWorker{done: make(chan struct{}), readyDone: make(chan struct{}), agentStartupTimedOut: true}
	close(timedOut.done)
	if !errors.Is(waitWorkerReady(t.Context(), timedOut), errAgentStartupTimeout) {
		t.Fatal("startup timeout was not preserved")
	}
	readyAfterExit := &managedWorker{done: make(chan struct{}), readyDone: make(chan struct{})}
	close(readyAfterExit.done)
	close(readyAfterExit.readyDone)
	if err := waitWorkerReady(t.Context(), readyAfterExit); err != nil {
		t.Fatal(err)
	}

	p1Hermetic(t)
	s := &server{root: t.TempDir()}
	machine := p1Machine(t, s, "p1-stop-missing")
	if _, err := s.StartMachine(t.Context(), &api.StartMachineRequest{Name: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("start missing machine = %v", err)
	}
	if _, err := s.StopMachine(t.Context(), &api.StopMachineRequest{Name: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("stop missing machine = %v", err)
	}
	if _, err := s.StopMachine(t.Context(), &api.StopMachineRequest{Name: "p1-stop-missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("stop without worker = %v", err)
	}
	if !s.workers.stopRequested[machine.GetId()] {
		t.Fatal("stop request was not recorded")
	}
}
