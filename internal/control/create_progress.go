package control

import (
	"context"
	"io"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type createProgressKey struct{}

type createProgress struct {
	updates chan *api.CreateMachineProgress
}

func (p *createProgress) phase(phase api.CreateMachinePhase) {
	select {
	case p.updates <- &api.CreateMachineProgress{Phase: phase}:
	default:
	}
}

func reportCreatePhase(ctx context.Context, phase api.CreateMachinePhase) {
	if p, ok := ctx.Value(createProgressKey{}).(*createProgress); ok {
		p.phase(phase)
	}
}

type progressWriter struct {
	writer    io.Writer
	progress  *createProgress
	bytes     uint64
	lastBytes uint64
	last      time.Time
}

func (w *progressWriter) Write(data []byte) (int, error) {
	n, err := w.writer.Write(data)
	w.bytes += uint64(n)
	now := time.Now()
	if now.Sub(w.last) >= 250*time.Millisecond {
		w.sample(now)
	}
	return n, err
}

func (w *progressWriter) sample(now time.Time) {
	elapsed := now.Sub(w.last)
	if w.bytes == w.lastBytes || elapsed <= 0 {
		return
	}
	// Reserve space for phase changes even if the stream is flow-controlled.
	if len(w.progress.updates) < cap(w.progress.updates)-8 {
		update := &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING, BytesDownloaded: w.bytes, BytesPerSecond: uint64(float64(w.bytes-w.lastBytes) / elapsed.Seconds())}
		select {
		case w.progress.updates <- update:
		default:
		}
	}
	w.last, w.lastBytes = now, w.bytes
}

func finishCreateDownload(writer io.Writer) {
	if w, ok := writer.(*progressWriter); ok {
		w.sample(time.Now())
	}
}

func createDownloadWriter(ctx context.Context, dst io.Writer) io.Writer {
	if p, ok := ctx.Value(createProgressKey{}).(*createProgress); ok {
		return &progressWriter{writer: dst, progress: p, last: time.Now()}
	}
	return dst
}

func (s *server) CreateMachineWithProgress(req *api.CreateMachineWithProgressRequest, stream api.MachineService_CreateMachineWithProgressServer) error {
	if _, ok := stream.Context().Deadline(); !ok {
		return status.Error(codes.InvalidArgument, "streaming RPC requires a deadline")
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	progress := &createProgress{updates: make(chan *api.CreateMachineProgress, 32)}
	ctx = context.WithValue(ctx, createProgressKey{}, progress)
	type createResult struct {
		response *api.CreateMachineResponse
		err      error
	}
	result := make(chan createResult, 1)
	go func() {
		response, err := s.createManagedMachine(ctx, req.GetRequest(), false)
		result <- createResult{response, err}
		close(progress.updates)
	}()
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case update, open := <-progress.updates:
			if !open {
				created := <-result
				if created.err != nil {
					return created.err
				}
				return stream.Send(&api.CreateMachineWithProgressResponse{Update: &api.CreateMachineWithProgressResponse_Result{Result: created.response}})
			}
			if err := stream.Send(&api.CreateMachineWithProgressResponse{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: update}}); err != nil {
				return err
			}
		}
	}
}
