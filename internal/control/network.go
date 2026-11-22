package control

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/worker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *server) fixtureVMNetReservation(m legacy.Machine) (*api.VmnetReservation, error) {
	if !s.fixtureWorkers || m.Config.Isolated || m.IsSystem() {
		return nil, nil
	}
	return readVMNetReservation(m.Directory, m.ID)
}

func readVMNetReservation(directory, id string) (*api.VmnetReservation, error) {
	data, _, err := readRegular(filepath.Join(directory, managedNetworkFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "read managed vmnet configuration: %v", err)
	}
	marker, _, err := readRegular(filepath.Join(directory, managedDiskMarker))
	if err != nil || string(marker) != id {
		return nil, status.Error(codes.FailedPrecondition, "vmnet reservation requires a matching managed disk marker")
	}
	fields := strings.Fields(string(data))
	shared := len(fields) >= 3 && fields[2] == "shared"
	if len(fields) != 2 && !shared {
		return nil, status.Error(codes.FailedPrecondition, "invalid managed vmnet configuration")
	}
	mac, err := worker.GuestNetworkMAC(fields[0], fields[1], id)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "invalid managed vmnet configuration: %v", err)
	}
	reservation := &api.VmnetReservation{Subnet: fields[0], GuestIp: fields[1], MacAddress: mac, Shared: shared}
	if shared {
		reservation.Forwards = fields[3:]
		if err := worker.ValidatePortForwards(reservation.Forwards); err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "invalid managed vmnet configuration: %v", err)
		}
	}
	return reservation, nil
}
