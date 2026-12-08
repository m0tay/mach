package control

import (
	"errors"
	"os"
	"path/filepath"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// retiredVMNetFile is the marker of a pre-0.28 vmnet reservation. Mach never
// created one in a released build, but a VM that has one must not silently
// start on NAT with a different address.
const retiredVMNetFile = "mach-vmnet"

func checkRetiredVMNet(directory string) error {
	_, err := os.Lstat(filepath.Join(directory, retiredVMNetFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return status.Errorf(codes.FailedPrecondition, "inspect %s: %v", retiredVMNetFile, err)
	}
	return status.Errorf(codes.FailedPrecondition,
		"this VM has a retired vmnet reservation (%s); vmnet reservations were replaced by named networks: "+
			"remove the file to start it on NAT, or recreate it with machctl vm create --network NAME",
		filepath.Join(directory, retiredVMNetFile))
}
