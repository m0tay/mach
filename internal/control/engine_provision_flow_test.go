package control

import (
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestEngineProvisionExitError(t *testing.T) {
	for _, test := range []struct {
		code    int32
		want    codes.Code
		message string
	}{
		{0, codes.OK, ""},
		{20, codes.FailedPrecondition, "Docker download checksum mismatch"},
		{21, codes.Unavailable, "Docker install failed: diagnostic"},
		{22, codes.Unavailable, "K3s install failed: diagnostic"},
		{1, codes.Internal, "engine provision exited with status 1: diagnostic"},
	} {
		err := engineProvisionExitError(test.code, "diagnostic")
		if got := status.Code(err); got != test.want || status.Convert(err).Message() != test.message {
			t.Errorf("exit %d: got %s %q, want %s %q", test.code, got, status.Convert(err).Message(), test.want, test.message)
		}
	}
}

func TestProvisionEngineMachineReusesUnmarkedSystem(t *testing.T) {
	want := legacy.Machine{ID: "system", Config: legacy.MachineConfig{Name: "mach-system"}}
	got, ok := provisionEngineMachine([]legacy.Machine{{ID: "user", Config: legacy.MachineConfig{Name: "debian"}}, want})
	if !ok || got.ID != want.ID {
		t.Fatalf("got %#v, %v; want mach-system", got, ok)
	}
}

func TestCreateMachineRejectsProtectedName(t *testing.T) {
	s := &server{root: t.TempDir()}
	_, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: "mach-system"})
	if status.Code(err) != codes.FailedPrecondition || status.Convert(err).Message() != "protected infrastructure cannot be created through the VM API" {
		t.Fatalf("got %v", err)
	}
}
