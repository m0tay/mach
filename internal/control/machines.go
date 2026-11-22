package control

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/worker"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var machineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}[a-z0-9]$|^[a-z0-9]$`)

func (s *server) CreateMachine(ctx context.Context, req *api.CreateMachineRequest) (*api.CreateMachineResponse, error) {
	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	cpus, memory, diskGiB := machineResources(req, state.Config)
	if diskGiB > math.MaxInt64>>30 {
		return nil, status.Error(codes.InvalidArgument, "disk size exceeds the maximum raw file size")
	}
	if memory > math.MaxUint64>>20 {
		return nil, status.Error(codes.InvalidArgument, "memory MiB exceeds the maximum byte count")
	}
	if req.GetEnsureDefault() && state.Config.DefaultMachine != "" {
		return &api.CreateMachineResponse{Operation: &api.Operation{
			Resource: state.Config.DefaultMachine, State: "existing",
		}}, nil
	}
	if req.GetEnsureDefault() && (req.GetImage() != "" || !s.managedVMCreation()) {
		return nil, status.Error(codes.Unavailable, "default VM creation requires a controller with managed cloud VM support")
	}
	name := strings.ToLower(req.GetName())
	if name == "" {
		name = strings.ToLower(req.GetDistro())
		base := name
		for suffix := 2; ; suffix++ {
			available := true
			for _, existing := range state.Machines {
				if strings.EqualFold(existing.Config.Name, name) {
					available = false
					break
				}
			}
			if available {
				break
			}
			name = fmt.Sprintf("%s-%d", base, suffix)
		}
	}
	if !machineName.MatchString(name) {
		return nil, status.Error(codes.InvalidArgument, "machine name must contain only lowercase letters, digits, and internal hyphens")
	}
	if isProtectedName(name) {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure cannot be created through the VM API")
	}
	for _, existing := range state.Machines {
		if strings.EqualFold(existing.Config.Name, name) {
			return nil, status.Error(codes.AlreadyExists, "machine already exists")
		}
	}
	forwards := req.GetVmnetForwards()
	if len(forwards) != 0 && !req.GetVmnetShared() {
		return nil, status.Error(codes.InvalidArgument, "vmnet forwarding requires shared mode")
	}
	if err := worker.ValidatePortForwards(forwards); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	source := req.GetImage()
	var agent []byte
	managedImage := source == "" && s.managedVMCreation()
	if req.GetVmnetSubnet() != "" || req.GetVmnetGuestIp() != "" || req.GetVmnetShared() {
		if _, err := worker.GuestNetworkMAC(req.GetVmnetSubnet(), req.GetVmnetGuestIp(), ""); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		if !managedImage || req.GetIsolated() {
			return nil, status.Error(codes.FailedPrecondition, "vmnet requires a new non-isolated managed cloud fixture")
		}
	}
	if managedImage {
		agent, err = bundledGuestAgent()
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	if source == "" {
		source, err = ensurePreparedImage(ctx, s.root, req.GetDistro())
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := validateRawImage(source); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid prepared image: %v", err)
	}
	info, err := os.Stat(source)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	const gib = int64(1 << 30)
	minimumGiB := uint64((info.Size()-1)/gib) + 1
	if req.GetDiskGib() != 0 && int64(diskGiB)*gib < info.Size() {
		return nil, status.Error(codes.InvalidArgument, "requested disk size is smaller than the prepared image")
	}
	// A configured default may be smaller than a newer image. Keep the full image.
	expandDisk := diskGiB >= minimumGiB
	diskGiB = max(diskGiB, minimumGiB)
	id, err := randomID()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	directory := filepath.Join(state.Config.MachinesDir, name)
	if err := os.MkdirAll(filepath.Dir(directory), 0o700); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := os.Mkdir(directory, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, status.Error(codes.AlreadyExists, "machine directory already exists")
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(directory)
		}
	}()
	if agent != nil {
		mac := ""
		if subnet := req.GetVmnetSubnet(); subnet != "" {
			mac, err = worker.GuestNetworkMAC(subnet, req.GetVmnetGuestIp(), id)
			if err != nil {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
			config := subnet + "\n" + req.GetVmnetGuestIp() + "\n"
			if req.GetVmnetShared() {
				config += "shared\n"
				for _, rule := range forwards {
					config += rule + "\n"
				}
			}
			if err := os.WriteFile(filepath.Join(directory, managedNetworkFile), []byte(config), 0o600); err != nil {
				return nil, status.Error(codes.Internal, err.Error())
			}
		}
		if err := createAgentSeed(ctx, directory, id, name, agent, !req.GetIsolated(), mac); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	disk := filepath.Join(directory, "disk.raw")
	if err := cloneOrCopy(source, disk); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if expandDisk {
		if err := os.Truncate(disk, int64(diskGiB)*gib); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	machine := legacy.Machine{
		ID: id, Directory: directory, CreatedAt: time.Now().UTC(), State: legacy.RecordedState{Name: "stopped"},
		Config: legacy.MachineConfig{Name: name, Distro: strings.ToLower(req.GetDistro()), Architecture: "aarch64", CPUs: cpus,
			MemoryMiB: memory, DiskGiB: diskGiB, Isolated: req.GetIsolated()},
	}
	data, err := yaml.Marshal(machine)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := writeAtomic(filepath.Join(directory, "machine.yaml"), data, 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if state.Config.DefaultMachine == "" {
		if err := patchConfigDefault(s.root, name); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	committed = true
	return &api.CreateMachineResponse{Operation: &api.Operation{Resource: name, State: "stopped"}}, nil
}

func machineResources(req *api.CreateMachineRequest, config legacy.Config) (uint32, uint64, uint64) {
	cpus := cmp.Or(req.GetCpus(), config.DefaultCPUs, 2)
	memory := cmp.Or(req.GetMemoryMib(), config.DefaultMemoryMiB, config.DefaultMemoryMB, 2048)
	disk := cmp.Or(req.GetDiskGib(), config.DefaultDiskGiB, config.DefaultDiskGB)
	if disk == 0 && req.GetImage() == "" {
		disk = 20
	}
	return cpus, memory, disk
}

func (s *server) DeleteMachine(ctx context.Context, req *api.DeleteMachineRequest) (*api.DeleteMachineResponse, error) {
	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	var target *legacy.Machine
	for index := range state.Machines {
		if strings.EqualFold(state.Machines[index].Config.Name, req.GetName()) || state.Machines[index].ID == req.GetName() {
			target = &state.Machines[index]
			break
		}
	}
	if target == nil {
		return nil, status.Error(codes.NotFound, "machine not found")
	}
	if target.IsSystem() {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure cannot be deleted through the VM API")
	}
	if err := checkQuiescent(state); err != nil {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	if s.workers.state(target.ID) != "unknown" {
		return nil, status.Error(codes.FailedPrecondition, "stop the controller-owned worker before deleting the machine")
	}
	root, err := filepath.EvalSymlinks(state.Config.MachinesDir)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	info, err := os.Lstat(target.Directory)
	if err != nil || !info.IsDir() {
		return nil, status.Error(codes.FailedPrecondition, "machine directory must be a real directory")
	}
	directory, err := filepath.EvalSymlinks(target.Directory)
	if err != nil || filepath.Dir(directory) != root {
		return nil, status.Error(codes.FailedPrecondition, "machine directory is outside the managed state root")
	}
	lease, err := lockPersistentWorker(s.root, target.ID)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	if err := atomicWrite(filepath.Join(s.root, "migration-rollback-blocked"), []byte("VM disk deletion\n"), 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := os.RemoveAll(directory); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if state.Config.DefaultMachine == target.Config.Name {
		if err := patchConfigDefault(s.root, ""); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	return &api.DeleteMachineResponse{Operation: &api.Operation{Resource: target.Config.Name, State: "deleted"}}, nil
}

func (s *server) SetDefaultMachine(ctx context.Context, req *api.SetDefaultMachineRequest) (*api.SetDefaultMachineResponse, error) {
	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	for _, machine := range state.Machines {
		if !machine.IsSystem() && (strings.EqualFold(machine.Config.Name, req.GetName()) || machine.ID == req.GetName()) {
			if err := patchConfigDefault(s.root, machine.Config.Name); err != nil {
				return nil, status.Error(codes.Internal, err.Error())
			}
			return &api.SetDefaultMachineResponse{Machine: s.snapshot(state.Config, machine)}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "machine not found")
}

func isProtectedName(name string) bool {
	switch name {
	case "mach-system", "mach-docker", "mach-k8s", "mach-kubernetes":
		return true
	default:
		return false
	}
}

func randomID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", value[:4], value[4:6], value[6:8], value[8:10], value[10:]), nil
}

func cloneOrCopy(source, target string) error {
	if err := worker.CloneDisk(source, target); err == nil {
		return nil
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Sync(), out.Close())
}

func patchConfigDefault(root, name string) error {
	return patchConfig(root, "default_machine", name)
}

func patchConfig(root, key string, value any) error {
	path := filepath.Join(root, "config.yaml")
	data, mode, err := readRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		jsonPath := filepath.Join(root, "config.json")
		legacyData, legacyMode, legacyErr := readRegular(jsonPath)
		if legacyErr == nil {
			return patchJSONConfig(jsonPath, legacyData, legacyMode.Perm(), key, value)
		}
		if !errors.Is(legacyErr, os.ErrNotExist) {
			return legacyErr
		}
		mode = 0o600
	} else if err != nil {
		return err
	}

	document, err := decodeConfig(data)
	if err != nil {
		return err
	}
	var node yaml.Node
	if err := node.Encode(value); err != nil {
		return err
	}
	mapping := document.Content[0]
	if key == "default_disk_gib" && configValue(mapping, key) == nil && configValue(mapping, "default_disk_gb") != nil {
		key = "default_disk_gb"
	}
	setConfigValue(mapping, key, &node)
	encoded, err := yaml.Marshal(document)
	if err != nil {
		return err
	}
	return writeAtomic(path, encoded, mode.Perm())
}

func patchJSONConfig(path string, data []byte, mode os.FileMode, key string, value any) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("legacy configuration must be a JSON object")
	}
	encodedValue, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if key == "default_disk_gib" && fields[key] == nil && fields["default_disk_gb"] != nil {
		key = "default_disk_gb"
	}
	fields[key] = encodedValue
	encoded, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(encoded, '\n'), mode)
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".mach-state-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := errors.Join(temporary.Sync(), temporary.Close()); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}
