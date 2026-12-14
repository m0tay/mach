package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// newDefaultFixture creates two VMs, "good" (the default) and "other".
func newDefaultFixture(t *testing.T) (*server, string) {
	t.Helper()
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	for _, name := range []string{"good", "other"} {
		if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Name: name, Image: image}); err != nil {
			t.Fatal(err)
		}
	}
	return s, root
}

func TestGetMachineReportsMissingDefault(t *testing.T) {
	s, root := newDefaultFixture(t)
	if err := patchConfigDefault(root, "ghost"); err != nil {
		t.Fatal(err)
	}
	_, err := s.GetMachine(t.Context(), &api.GetMachineRequest{})
	if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), `default machine "ghost" no longer exists`) ||
		!strings.Contains(err.Error(), "machctl vm default NAME") {
		t.Fatalf("missing default: %v", err)
	}
	// A named lookup keeps the plain message, and other VMs still resolve.
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "ghost"}); !strings.Contains(err.Error(), `machine "ghost" not found`) {
		t.Fatalf("named missing VM: %v", err)
	}
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "other"}); err != nil {
		t.Fatalf("other VM must resolve: %v", err)
	}
	// Choosing a new default recovers.
	if _, err := s.SetDefaultMachine(t.Context(), &api.SetDefaultMachineRequest{Name: "other"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetMachine(t.Context(), &api.GetMachineRequest{}); err != nil || got.GetMachine().GetName() != "other" {
		t.Fatalf("new default: %v, %v", got, err)
	}
}

func TestBrokenDefaultFailsGracefullyAndOthersKeepWorking(t *testing.T) {
	s, root := newDefaultFixture(t)
	if err := os.WriteFile(filepath.Join(root, "machines", "good", "machine.yaml"), []byte("name: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.GetMachine(t.Context(), &api.GetMachineRequest{})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), `default machine "good" is broken`) ||
		!strings.Contains(err.Error(), "machctl vm default NAME") {
		t.Fatalf("broken default: %v", err)
	}
	if _, err := s.GetMachine(t.Context(), &api.GetMachineRequest{Name: "good"}); status.Code(err) != codes.FailedPrecondition ||
		strings.Contains(err.Error(), "vm default") {
		t.Fatalf("broken named VM: %v", err)
	}
	listed, err := s.ListMachines(t.Context(), &api.ListMachinesRequest{})
	if err != nil {
		t.Fatalf("one broken VM must not break the listing: %v", err)
	}
	states := map[string]*api.Machine{}
	for _, m := range listed.GetMachines() {
		states[m.GetName()] = m
	}
	if b := states["good"]; b == nil || b.GetState() != "broken" || b.GetProblem() == "" || !b.GetDefaultMachine() {
		t.Fatalf("broken row: %v", b)
	}
	if o := states["other"]; o == nil || o.GetState() == "broken" {
		t.Fatalf("other row: %v", o)
	}
	if _, err := s.SetDefaultMachine(t.Context(), &api.SetDefaultMachineRequest{Name: "other"}); err != nil {
		t.Fatalf("set another default with a broken VM present: %v", err)
	}
}

func TestBrokenSystemVMHiddenUnlessRequested(t *testing.T) {
	s, root := newDefaultFixture(t)
	dir := filepath.Join(root, "machines", "mach-system")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine.yaml"), []byte("["), 0o600); err != nil {
		t.Fatal(err)
	}
	count := func(system bool) int {
		listed, err := s.ListMachines(t.Context(), &api.ListMachinesRequest{IncludeSystem: system})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range listed.GetMachines() {
			if m.GetName() == "mach-system" && m.GetSystem() {
				n++
			}
		}
		return n
	}
	if count(false) != 0 || count(true) != 1 {
		t.Fatal("a broken system VM is listed only with --system")
	}
}
