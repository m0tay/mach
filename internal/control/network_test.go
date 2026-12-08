package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRetiredVMNetMarkerBlocksStartWithGuidance(t *testing.T) {
	directory := t.TempDir()
	if err := checkRetiredVMNet(directory); err != nil {
		t.Fatalf("no marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, retiredVMNetFile), []byte("192.168.75.0/24\n192.168.75.28\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkRetiredVMNet(directory)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "--network NAME") {
		t.Fatalf("retired marker: %v", err)
	}
	notDir := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkRetiredVMNet(notDir); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("directory is a file: %v", err)
	}
}
