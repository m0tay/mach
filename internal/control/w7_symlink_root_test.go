package control

import (
	"os"
	"path/filepath"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
)

// TestW7CloneAndImportThroughSymlinkedRoot covers a state root reached
// through a symlink (macOS /tmp -> /private/tmp): the commit re-check must
// not mistake the operation's own staging directory for an existing VM.
func TestW7CloneAndImportThroughSymlinkedRoot(t *testing.T) {
	s, _ := l1ManagedSource(t)
	link := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(s.root, link); err != nil {
		t.Fatal(err)
	}
	s.root = link
	if _, err := s.CloneMachine(t.Context(), &api.CloneMachineRequest{Source: "source", Name: "copy"}); err != nil {
		t.Fatalf("clone through symlinked root: %v", err)
	}
	image := filepath.Join(t.TempDir(), "import.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportMachine(t.Context(), &api.ImportMachineRequest{Source: image, Name: "imported"}); err != nil {
		t.Fatalf("import through symlinked root: %v", err)
	}
}
