package guest

import (
	"context"
	"errors"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestShutdownRetriesAndConflictingAction(t *testing.T) {
	calls := 0
	agent := &Agent{requestShutdown: func(_ context.Context, reboot bool) error {
		if reboot {
			t.Fatal("unexpected reboot")
		}
		calls++
		if calls == 1 {
			return errors.New("fixture init system unavailable")
		}
		return nil
	}}
	request := &api.ShutdownRequest{}
	if _, err := agent.Shutdown(t.Context(), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("failed shutdown: %v", err)
	}
	for range 2 {
		if _, err := agent.Shutdown(t.Context(), request); err != nil {
			t.Fatalf("shutdown retry: %v", err)
		}
	}
	if calls != 2 {
		t.Fatalf("idempotent retry scheduled shutdown %d times", calls)
	}
	if _, err := agent.Shutdown(t.Context(), &api.ShutdownRequest{Reboot: true}); status.Code(err) != codes.Aborted {
		t.Fatalf("conflicting shutdown: %v", err)
	}
}
