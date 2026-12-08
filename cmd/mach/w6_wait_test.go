package main

import (
	"context"
	"strings"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type w6Client struct {
	api.MachineServiceClient
	states []string
	calls  int
}

func (c *w6Client) GetMachine(context.Context, *api.GetMachineRequest, ...grpc.CallOption) (*api.GetMachineResponse, error) {
	state := c.states[min(c.calls, len(c.states)-1)]
	c.calls++
	if state == "error" {
		return nil, status.Error(codes.NotFound, "gone")
	}
	return &api.GetMachineResponse{Machine: &api.Machine{Name: "dev", State: state}}, nil
}

func TestW6WaitMachineReady(t *testing.T) {
	old := machineReadyPoll
	machineReadyPoll = time.Millisecond
	t.Cleanup(func() { machineReadyPoll = old })
	for _, tc := range []struct {
		name   string
		states []string
		code   codes.Code
		want   string
	}{
		{"ready after starting", []string{"starting", "starting", "running"}, codes.OK, ""},
		{"already running", []string{"running"}, codes.OK, ""},
		{"worker exited", []string{"starting", "stopped"}, codes.Unavailable, "machctl vm logs dev"},
		{"lookup fails", []string{"error"}, codes.NotFound, "gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &w6Client{states: tc.states}
			started := &api.StartMachineResponse{Operation: &api.Operation{Resource: "dev", State: "starting"}}
			got, err := waitMachineReady(t.Context(), client, started)
			if status.Code(err) != tc.code || (tc.want != "" && !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %v containing %q", err, tc.code, tc.want)
			}
			if err == nil && got.GetOperation().GetState() != "running" {
				t.Fatalf("state = %q", got.GetOperation().GetState())
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := waitMachineReady(ctx, &w6Client{states: []string{"starting"}}, &api.StartMachineResponse{Operation: &api.Operation{Resource: "dev"}})
	if status.Code(err) != codes.DeadlineExceeded || !strings.Contains(err.Error(), "keeps booting") {
		t.Fatalf("deadline err = %v", err)
	}
}

func TestW6NoWaitFlag(t *testing.T) {
	for _, command := range []string{"start", "restart"} {
		parsed, ok := parseAdminCommand([]string{"vm", command, "dev", "--no-wait"})
		if !ok || !parsed.noWait || parsed.name != "dev" {
			t.Fatalf("vm %s --no-wait = %+v, %v", command, parsed, ok)
		}
	}
	if _, ok := parseAdminCommand([]string{"vm", "stop", "dev", "--no-wait"}); ok {
		t.Fatal("vm stop accepted --no-wait")
	}
}
