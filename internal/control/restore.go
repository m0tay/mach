package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/logx"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const restoreVMsFile = "restore-vms.json"

var restoreStartMachine = func(ctx context.Context, s *server, machine *api.Machine) error {
	_, err := s.StartMachine(ctx, &api.StartMachineRequest{Name: machine.GetId()})
	return err
}

var restoreStartDockerState = func(ctx context.Context, s *server, _ *api.Machine) error {
	policy, present, err := readDockerPolicy(s.root)
	if err != nil {
		return err
	}
	if !present || !policy.Enabled {
		return nil
	}
	_, err = s.setDockerState(ctx, "running")
	return err
}

func restoreNamedMachine(ctx context.Context, s *server, machine *api.Machine) error {
	state, err := legacy.Load(s.root)
	if err != nil {
		return err
	}
	var descriptor *legacy.Machine
	for index := range state.Machines {
		if state.Machines[index].ID == machine.GetId() {
			descriptor = &state.Machines[index]
			break
		}
	}
	if descriptor == nil {
		return os.ErrNotExist
	}
	marker, err := networkMarkerForMachine(descriptor.Directory)
	if err != nil {
		return err
	}
	if marker == nil {
		return restoreStartMachine(ctx, s, machine)
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if _, lastErr = helperNetwork(ctx, marker.Name); lastErr == nil {
			return restoreStartMachine(ctx, s, machine)
		}
		if attempt == 3 {
			break
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("named network %q is unavailable during restore: %w", marker.Name, lastErr)
}

func restoreVMsPath(root string) string {
	return filepath.Join(root, restoreVMsFile)
}

func readRestoreVMs(root string) ([]string, error) {
	data, _, err := readRegular(restoreVMsPath(root))
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil || ids == nil {
		if err == nil {
			err = errors.New("restore VM set must be a JSON array")
		}
		return nil, fmt.Errorf("parse restore VM set: %w", err)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("parse restore VM set: empty machine ID")
		}
		seen[id] = struct{}{}
	}
	ids = ids[:0]
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func writeRestoreVMs(root string, ids []string) error {
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) != "" {
			seen[id] = struct{}{}
		}
	}
	ids = ids[:0]
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	data, err := json.MarshalIndent(ids, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(restoreVMsPath(root), append(data, '\n'), 0o600)
}

func (s *server) restoreVMIDs() []string {
	if s.root == "" {
		return nil
	}
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	s.ensureRestoreLoadedLocked()
	ids := make([]string, 0, len(s.restoreIDs))
	for id := range s.restoreIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s *server) ensureRestoreLoadedLocked() {
	if !s.restoreLoaded {
		ids, err := readRestoreVMs(s.root)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				logx.From(context.Background()).Info("restore VM set missing", "path", restoreVMsPath(s.root))
			} else {
				logx.From(context.Background()).Warn("restore VM set unreadable", "path", restoreVMsPath(s.root), "error", err)
			}
			ids = nil
		}
		s.restoreIDs = make(map[string]struct{}, len(ids))
		for _, id := range ids {
			s.restoreIDs[id] = struct{}{}
		}
		s.restoreLoaded = true
	}
}

func (s *server) updateRestoreVM(id string, running bool) {
	if s.root == "" || id == "" {
		return
	}
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	s.ensureRestoreLoadedLocked()
	if s.restoreIDs == nil {
		s.restoreIDs = make(map[string]struct{})
	}
	_, present := s.restoreIDs[id]
	if present == running {
		return
	}
	if running {
		s.restoreIDs[id] = struct{}{}
	} else {
		delete(s.restoreIDs, id)
	}
	ids := make([]string, 0, len(s.restoreIDs))
	for current := range s.restoreIDs {
		ids = append(ids, current)
	}
	if err := writeRestoreVMs(s.root, ids); err != nil {
		logx.From(context.Background()).Warn("restore VM set write failed", "path", restoreVMsPath(s.root), "error", err)
	}
}

func (s *server) addRestoreVM(id string)    { s.updateRestoreVM(id, true) }
func (s *server) removeRestoreVM(id string) { s.updateRestoreVM(id, false) }

func (s *server) restoreOnStartup(ctx context.Context) {
	if !s.nativeWorkers || s.fixtureWorkers {
		return
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		logx.From(ctx).Warn("VM restore inventory unavailable", "error", err)
		return
	}
	if !state.Config.RestoreVMs {
		logx.From(ctx).Info("VM restore disabled")
		return
	}
	for _, id := range s.restoreVMIDs() {
		started := time.Now()
		var descriptor *legacy.Machine
		duplicate := false
		for index := range state.Machines {
			if state.Machines[index].ID == id {
				if descriptor != nil {
					duplicate = true
					break
				}
				descriptor = &state.Machines[index]
			}
		}
		if duplicate {
			s.restoreResult(ctx, id, id, started, errors.New("machine identity is duplicated in controller metadata"))
			continue
		}
		if descriptor == nil {
			s.removeRestoreVM(id)
			s.restoreResult(ctx, id, id, started, os.ErrNotExist)
			continue
		}
		machine := &api.Machine{
			Id: descriptor.ID, Name: descriptor.Config.Name, Distro: descriptor.Config.Distro,
			Architecture: descriptor.Config.Architecture, Cpus: descriptor.Config.CPUs,
			MemoryMib: descriptor.Config.MemoryMiB, DiskGib: descriptor.Config.DiskGiB,
			Isolated: descriptor.Config.Isolated, System: descriptor.IsSystem(),
		}
		if state := s.workers.state(id); state != "unknown" && !machine.GetSystem() {
			s.restoreResult(ctx, machine.GetName(), machine.GetName(), started, nil)
			continue
		}
		if machine.GetSystem() {
			err = restoreStartDockerState(ctx, s, machine)
		} else {
			err = restoreNamedMachine(ctx, s, machine)
		}
		s.restoreResult(ctx, machine.GetName(), machine.GetName(), started, err)
	}
}

func (s *server) restoreResult(ctx context.Context, name, resource string, started time.Time, err error) {
	outcome := "restored"
	if err != nil {
		outcome = "restore_failed"
	}
	attrs := []any{"machine", name, "outcome", outcome, "duration_ms", logx.Ms(time.Since(started))}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	logx.From(ctx).Info("VM restore", attrs...)
	kind := "vm.restored"
	if err != nil {
		kind = "vm.restore_failed"
	}
	s.events.publish(kind, resource, outcome, timestamppb.Now())
}
