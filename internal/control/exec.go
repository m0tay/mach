package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var errAgentStartupTimeout = errors.New("guest agent startup timed out")

var connectGuestWorker = connectSocket

var p6ExecClient = func(s *server, ctx context.Context, start *api.ExecStart) (guest.GuestServiceClient, func() error, error) {
	return s.execClient(ctx, start)
}

func (s *server) Exec(stream grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse]) (resultErr error) {
	first, err := stream.Recv()
	if err == io.EOF || (err == nil && first.GetStart() == nil) {
		return status.Error(codes.InvalidArgument, "first request must start a command")
	}
	if err != nil {
		return err
	}
	start := first.GetStart()
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	client, cleanup, err := p6ExecClient(s, ctx, start)
	if err != nil {
		return err
	}
	defer func() {
		if cleanupErr := cleanup(); cleanupErr != nil && resultErr == nil {
			resultErr = status.Error(codes.Internal, cleanupErr.Error())
		}
	}()
	initial := &guest.ExecStart{
		User: start.GetUser(), WorkingDirectory: start.GetWorkingDirectory(), WorkingDirectoryOptional: start.GetWorkingDirectoryOptional(), Arguments: start.GetArguments(),
		Environment: start.GetEnvironment(), Terminal: start.GetTerminal(), Rows: start.GetRows(), Columns: start.GetColumns(),
	}
	commands, err := openGuestExec(ctx, client, initial)
	if status.Code(err) == codes.Unavailable && start.GetEphemeralDistro() == "" {
		// A cached guest connection can die between its state check and use.
		// Nothing has run yet, so reconnect, re-verify, and try once more.
		s.dropGuestConn(ctx, start.GetMachine())
		_ = cleanup()
		client, cleanup, err = p6ExecClient(s, ctx, start)
		if err != nil {
			// The deferred cleanup must not call a nil function.
			cleanup = func() error { return nil }
			return err
		}
		commands, err = openGuestExec(ctx, client, initial)
	}
	if err != nil {
		return err
	}
	inputResult := make(chan error, 1)
	go func() {
		if err := relayExecInput(stream, commands); err != nil && !errors.Is(err, io.EOF) {
			inputResult <- err
			cancel()
		}
	}()
	for {
		message, err := commands.Recv()
		if err != nil {
			select {
			case inputErr := <-inputResult:
				return inputErr
			default:
			}
			if err == io.EOF {
				return status.Error(codes.Internal, "guest exec ended without an exit status")
			}
			return err
		}
		response := &api.ExecResponse{}
		switch payload := message.GetPayload().(type) {
		case *guest.ExecResponse_Stdout:
			response.Payload = &api.ExecResponse_Stdout{Stdout: payload.Stdout}
		case *guest.ExecResponse_Stderr:
			response.Payload = &api.ExecResponse_Stderr{Stderr: payload.Stderr}
		case *guest.ExecResponse_ExitCode:
			response.Payload = &api.ExecResponse_ExitCode{ExitCode: payload.ExitCode}
			return stream.Send(response)
		case *guest.ExecResponse_Error:
			response.Payload = &api.ExecResponse_Error{Error: payload.Error}
		default:
			return status.Error(codes.Internal, "unknown guest exec response")
		}
		if err := stream.Send(response); err != nil {
			return err
		}
	}
}

// openGuestExec starts the command. A dead connection can accept the stream
// and the start message, so a send failure reports the stream's real status.
func openGuestExec(ctx context.Context, client guest.GuestServiceClient, initial *guest.ExecStart) (grpc.BidiStreamingClient[guest.ExecRequest, guest.ExecResponse], error) {
	commands, err := client.Exec(ctx)
	if err != nil {
		return nil, err
	}
	if err := commands.Send(&guest.ExecRequest{Payload: &guest.ExecRequest_Start{Start: initial}}); err != nil {
		if errors.Is(err, io.EOF) {
			_, err = commands.Recv()
		}
		return nil, err
	}
	return commands, nil
}

func (s *server) execClient(ctx context.Context, start *api.ExecStart) (guest.GuestServiceClient, func() error, error) {
	if start.GetEphemeralDistro() != "" {
		if start.GetMachine() != "" || len(start.GetArguments()) == 0 {
			return nil, nil, status.Error(codes.InvalidArgument, "ephemeral execution needs a distro and command")
		}
		return s.ephemeralClient(ctx, start.GetEphemeralDistro())
	}
	return s.machineGuestClient(ctx, start.GetMachine())
}

func (s *server) machineGuestClient(ctx context.Context, name string) (guest.GuestServiceClient, func() error, error) {
	return s.machineGuestClientMode(ctx, name, true)
}

func (s *server) runningMachineGuestClient(ctx context.Context, name string) (guest.GuestServiceClient, func() error, error) {
	return s.machineGuestClientMode(ctx, name, false)
}

func (s *server) machineGuestClientMode(ctx context.Context, name string, start bool) (guest.GuestServiceClient, func() error, error) {
	result, err := s.GetMachine(ctx, &api.GetMachineRequest{Name: name})
	if err != nil {
		return nil, nil, err
	}
	id := result.GetMachine().GetId()
	if cached, ok := s.cachedGuestClient(id); ok {
		return cached, func() error { return nil }, nil
	}
	connection, err := connectGuestWorker(GuestSocketPath(s.root, id))
	if err != nil {
		return nil, nil, status.Error(codes.Unavailable, err.Error())
	}
	cleanup := func() error { return connection.Close() }

	// The worker's socket is local to the same user. Confirm that it is
	// forwarding the selected VM before sending the guest command.
	client := guest.NewGuestServiceClient(connection)
	_, err = probeGuest(ctx, client, id)
	if err != nil && start && s.nativeWorkers && status.Code(err) != codes.FailedPrecondition {
		if worker, started := s.startWorker(ctx, result.GetMachine()); started == nil {
			err = s.waitForWorker(ctx, client, worker, result.GetMachine())
			if errors.Is(err, errAgentStartupTimeout) && s.claimWorkerRetry(worker, ctx) {
				s.events.publish("worker.retry", result.GetMachine().GetName(), "retrying after guest agent startup timeout", timestamppb.Now())
				_ = connection.Close()
				if retry, retryErr := s.startWorkerRetry(ctx, result.GetMachine()); retryErr == nil {
					var retryConnection *grpc.ClientConn
					retryConnection, retryErr = connectGuestWorker(GuestSocketPath(s.root, id))
					if retryErr == nil {
						connection = retryConnection
						client = guest.NewGuestServiceClient(connection)
						err = s.waitForWorker(ctx, client, retry, result.GetMachine())
					} else {
						err = status.Error(codes.Unavailable, retryErr.Error())
					}
				} else {
					err = retryErr
				}
			}
		} else {
			err = started
		}
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if shared, ok := s.cacheGuestConn(id, connection); ok {
		if shared != connection {
			cleanup()
		}
		return guest.NewGuestServiceClient(shared), func() error { return nil }, nil
	}
	return client, cleanup, nil
}

// cachedGuestClient returns the verified connection to id's current ready
// worker. The connection was identity-checked when it was cached, is tied to
// that worker generation, and is only reused while it is still connected, so
// a replaced or exited worker always falls back to a fresh probe.
func (s *server) cachedGuestClient(id string) (guest.GuestServiceClient, bool) {
	r := &s.workers
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.byID[id]
	if w == nil || !w.ready || w.stopping || w.guestConn == nil || w.guestConn.GetState() != connectivity.Ready {
		return nil, false
	}
	return guest.NewGuestServiceClient(w.guestConn), true
}

// cacheGuestConn records a connection whose guest identity was just verified
// for id's current ready worker. It returns the connection to use, which is an
// already cached one when a concurrent caller won the race.
func (s *server) cacheGuestConn(id string, conn *grpc.ClientConn) (*grpc.ClientConn, bool) {
	r := &s.workers
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.byID[id]
	if w == nil || !w.ready || w.stopping {
		return nil, false
	}
	if w.guestConn != nil && w.guestConn.GetState() == connectivity.Ready {
		return w.guestConn, true
	}
	if w.guestConn != nil {
		_ = w.guestConn.Close()
	}
	w.guestConn = conn
	return conn, true
}

// dropGuestConn forgets a cached connection that is no longer connected, so
// the next caller reconnects and re-verifies the guest. A connection that is
// still Ready is kept: other streams (such as Docker relays) share it, and a
// stream-level Unavailable does not mean the connection itself died.
func (s *server) dropGuestConn(ctx context.Context, name string) {
	result, err := s.GetMachine(ctx, &api.GetMachineRequest{Name: name})
	if err != nil {
		return
	}
	r := &s.workers
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.byID[result.GetMachine().GetId()]; w != nil && w.guestConn != nil && w.guestConn.GetState() != connectivity.Ready {
		_ = w.guestConn.Close()
		w.guestConn = nil
	}
}

func relayExecInput(source grpc.BidiStreamingServer[api.ExecRequest, api.ExecResponse], target grpc.BidiStreamingClient[guest.ExecRequest, guest.ExecResponse]) error {
	for {
		request, err := source.Recv()
		if err == io.EOF {
			return target.CloseSend()
		}
		if err != nil {
			return err
		}
		out := &guest.ExecRequest{}
		switch payload := request.GetPayload().(type) {
		case *api.ExecRequest_Stdin:
			out.Payload = &guest.ExecRequest_Stdin{Stdin: payload.Stdin}
		case *api.ExecRequest_StdinEof:
			out.Payload = &guest.ExecRequest_StdinEof{StdinEof: payload.StdinEof}
		case *api.ExecRequest_Resize:
			out.Payload = &guest.ExecRequest_Resize{Resize: &guest.TerminalResize{
				Rows: payload.Resize.GetRows(), Columns: payload.Resize.GetColumns(),
			}}
		case *api.ExecRequest_Signal:
			out.Payload = &guest.ExecRequest_Signal{Signal: guest.ExecSignal(payload.Signal)}
		default:
			return status.Error(codes.InvalidArgument, "invalid guest exec input")
		}
		if err := target.Send(out); err != nil {
			return err
		}
	}
}

// guestIPRefreshWindow bounds how long the controller keeps asking a ready
// guest for its address. The agent starts before networking, so a fast boot can
// become ready before DHCP finishes; without a refresh the VM would report no
// IP until its next start.
const guestIPRefreshWindow = time.Minute

func (s *server) refreshWorkerIP(worker *managedWorker, id string) {
	conn, err := connectGuestWorker(GuestSocketPath(s.root, id))
	if err != nil {
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), guestIPRefreshWindow)
	defer cancel()
	go func() {
		select {
		case <-worker.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	if ip := pollGuestIP(ctx, guest.NewGuestServiceClient(conn), id, 500*time.Millisecond); ip != "" {
		s.workers.setIPAddress(id, worker, ip)
	}
}

// probeWorkerIP asks a ready guest with no recorded address for one, so
// inspect does not trail the guest's DHCP lease by a refresh tick.
func (s *server) probeWorkerIP(id string) string {
	s.workers.mu.Lock()
	worker := s.workers.byID[id]
	s.workers.mu.Unlock()
	if worker == nil {
		return ""
	}
	conn, err := connectGuestWorker(GuestSocketPath(s.root, id))
	if err != nil {
		return ""
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	health, err := probeGuest(ctx, guest.NewGuestServiceClient(conn), id)
	if err != nil || len(health.GetIpAddresses()) == 0 {
		return ""
	}
	ip := health.GetIpAddresses()[0]
	if !s.workers.setIPAddress(id, worker, ip) {
		_, ip = s.workers.snapshot(id)
	}
	return ip
}

// pollGuestIP returns the guest's first reported address, or "" when ctx ends.
func pollGuestIP(ctx context.Context, client guest.GuestServiceClient, id string, interval time.Duration) string {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if health, err := probeGuest(ctx, client, id); err == nil && len(health.GetIpAddresses()) > 0 {
			return health.GetIpAddresses()[0]
		} else if status.Code(err) == codes.FailedPrecondition {
			return ""
		}
		select {
		case <-ctx.Done():
			return ""
		case <-tick.C:
		}
	}
}

func probeGuest(ctx context.Context, client guest.GuestServiceClient, id string) (*guest.HealthResponse, error) {
	healthCtx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	health, err := client.Health(healthCtx, &guest.HealthRequest{})
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "guest agent is unavailable: %s", status.Convert(err).Message())
	}
	if health.GetMachineId() != id {
		return nil, status.Error(codes.FailedPrecondition, "worker returned an unexpected guest identity")
	}
	return health, nil
}

func (s *server) waitForWorker(ctx context.Context, client guest.GuestServiceClient, worker *managedWorker, machine *api.Machine) error {
	startup, stop := context.WithTimeout(ctx, 3*time.Minute+15*time.Second)
	defer stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-worker.done:
			if worker.agentStartupTimedOut {
				return fmt.Errorf("%w: VM worker exited. See %s", errAgentStartupTimeout, worker.logPath)
			}
			return status.Errorf(codes.Unavailable, "VM worker exited. See %s", worker.logPath)
		case <-startup.Done():
			return status.Errorf(codes.Unavailable, "VM worker readiness timed out. See %s", worker.logPath)
		case <-tick.C:
			health, err := probeGuest(startup, client, machine.GetId())
			if err == nil {
				ipAddress := ""
				if len(health.GetIpAddresses()) > 0 {
					ipAddress = health.GetIpAddresses()[0]
				}
				if worker.directory == "" {
					worker.ready = true
					worker.readyOnce.Do(func() { close(worker.readyDone) })
					worker.releaseBootSlot()
					s.events.publish("worker.ready", machine.GetName(), "", timestamppb.Now())
				} else {
					if err := s.workerReady(machine.GetId(), machine.GetName(), worker, ipAddress); err != nil {
						return err
					}
					if ipAddress == "" {
						go s.refreshWorkerIP(worker, machine.GetId())
					}
				}
				return nil
			}
			if status.Code(err) == codes.FailedPrecondition {
				return err
			}
		}
	}
}
