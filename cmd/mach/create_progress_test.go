package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type createProgressTestClient struct {
	api.MachineServiceClient
	updates    []*api.CreateMachineWithProgressResponse
	streamErr  error
	result     *api.CreateMachineResponse
	unaryCalls int
}

func (c *createProgressTestClient) CreateMachine(context.Context, *api.CreateMachineRequest, ...grpc.CallOption) (*api.CreateMachineResponse, error) {
	c.unaryCalls++
	return c.result, nil
}

func (c *createProgressTestClient) CreateMachineWithProgress(context.Context, *api.CreateMachineWithProgressRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[api.CreateMachineWithProgressResponse], error) {
	if c.streamErr != nil {
		return nil, c.streamErr
	}
	return &createProgressTestStream{updates: c.updates}, nil
}

type createProgressTestStream struct {
	grpc.ClientStream
	updates []*api.CreateMachineWithProgressResponse
}

func (s *createProgressTestStream) Recv() (*api.CreateMachineWithProgressResponse, error) {
	if len(s.updates) == 0 {
		return nil, io.EOF
	}
	update := s.updates[0]
	s.updates = s.updates[1:]
	return update, nil
}

func TestCreateProgressPlainOutputAndResult(t *testing.T) {
	result := &api.CreateMachineResponse{Operation: &api.Operation{Resource: "created", State: "stopped"}}
	client := &createProgressTestClient{result: result, updates: []*api.CreateMachineWithProgressResponse{
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING, BytesDownloaded: 1024, BytesPerSecond: 100}}},
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING, BytesDownloaded: 2048, BytesPerSecond: 100}}},
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING}}},
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_PREPARING_DISK}}},
		{Update: &api.CreateMachineWithProgressResponse_Result{Result: result}},
	}}
	var stderr strings.Builder
	got, err := createMachineWithProgress(t.Context(), client, &api.CreateMachineRequest{}, &stderr)
	if err != nil || got != result {
		t.Fatalf("result=%p, err=%v; want original terminal response %p", got, err, result)
	}
	if want := "Downloading image\nVerifying image\nPreparing disk\n"; stderr.String() != want {
		t.Fatalf("plain progress output = %q; want %q", stderr.String(), want)
	}
	if client.unaryCalls != 0 {
		t.Fatalf("unary calls=%d; streaming result should be used", client.unaryCalls)
	}
}

func TestCreateProgressTTYUpdatesInPlaceAndFinishesLine(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	type readResult struct {
		text string
		err  error
	}
	outputRead := make(chan readResult, 1)
	go func() {
		text, err := bufio.NewReader(master).ReadString('\n')
		outputRead <- readResult{text, err}
	}()

	result := &api.CreateMachineResponse{Operation: &api.Operation{Resource: "created", State: "stopped"}}
	client := &createProgressTestClient{result: result, updates: []*api.CreateMachineWithProgressResponse{
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING, BytesDownloaded: 2 << 20, BytesPerSecond: 3 << 20}}},
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING}}},
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_PREPARING_DISK}}},
		{Update: &api.CreateMachineWithProgressResponse_Result{Result: result}},
	}}
	got, err := createMachineWithProgress(t.Context(), client, &api.CreateMachineRequest{}, slave)
	if err != nil || got != result {
		t.Fatalf("result=%p err=%v; want terminal result %p", got, err, result)
	}
	var output readResult
	select {
	case output = <-outputRead:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out reading final TTY progress line")
	}
	if output.err != nil {
		t.Fatal(output.err)
	}
	text := strings.ReplaceAll(output.text, "\r\n", "\n")
	if !strings.Contains(text, "2 MiB (3 MiB/s)") || !strings.Contains(text, "\r\x1b[2KVerifying image") || !strings.Contains(text, "\r\x1b[2KPreparing disk") {
		t.Fatalf("TTY progress output=%q; want in-place phases and byte rate", text)
	}
	if !strings.HasSuffix(text, "\n") {
		t.Fatalf("TTY output lacks terminating newline: %q", text)
	}
}

func TestCreateProgressFallsBackOnlyWhenInitiallyUnimplemented(t *testing.T) {
	result := &api.CreateMachineResponse{Operation: &api.Operation{State: "stopped"}}
	client := &createProgressTestClient{result: result, streamErr: status.Error(codes.Unimplemented, "old controller")}
	got, err := createMachineWithProgress(t.Context(), client, &api.CreateMachineRequest{}, io.Discard)
	if err != nil || got != result || client.unaryCalls != 1 {
		t.Fatalf("result=%p err=%v unary calls=%d; want unary fallback result %p", got, err, client.unaryCalls, result)
	}

	client = &createProgressTestClient{result: result, updates: []*api.CreateMachineWithProgressResponse{
		{Update: &api.CreateMachineWithProgressResponse_Progress{Progress: &api.CreateMachineProgress{Phase: api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING}}},
	}}
	if got, err := createMachineWithProgress(t.Context(), client, &api.CreateMachineRequest{}, io.Discard); got != nil || status.Code(err) != codes.Internal || client.unaryCalls != 0 {
		t.Fatalf("after-progress EOF result=%p err=%v unary calls=%d; want internal error without fallback", got, err, client.unaryCalls)
	}
}

func TestCreateProgressJSON(t *testing.T) {
	controller := &networkTestController{helper: &api.HelperStatus{Available: true}}
	startNetworkTestController(t, controller)
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), "machctl", []string{"vm", "create", "debian", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("JSON create exit=%d stderr=%q", code, stderr.String())
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("JSON stdout=%q: %v", stdout.String(), err)
	}
	operation, ok := value["operation"].(map[string]any)
	if !ok || operation["state"] != "created" {
		t.Fatalf("JSON create response=%#v; want existing operation result", value)
	}
	if stderr.Len() != 0 {
		t.Fatalf("JSON create wrote progress to stderr: %q", stderr.String())
	}
}
