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
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/distro"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/networkhelper"
	"github.com/m0tay/mach/internal/worker"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

var machineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}[a-z0-9]$|^[a-z0-9]$`)

func (s *server) CreateMachine(ctx context.Context, req *api.CreateMachineRequest) (*api.CreateMachineResponse, error) {
	return s.createManagedMachine(ctx, req, false)
}

// createManagedMachine creates a managed cloud VM. Protected names are only
// accepted for controller-owned infrastructure provisioning.
func (s *server) createManagedMachine(ctx context.Context, req *api.CreateMachineRequest, allowProtected bool) (response *api.CreateMachineResponse, resultErr error) {
	_, finish := lifecycleBegin(ctx, "create", "name", req.GetName(), "distro", req.GetDistro(), "cpus", req.GetCpus(), "memory", req.GetMemoryMib(), "disk", req.GetDiskGib(), "image", req.GetImage(), "isolated", req.GetIsolated())
	defer func() { finish(resultErr) }()
	// metadataMu is held only to reserve the name and to commit the machine;
	// the image download, seed and disk copy run unlocked so reads (vm ls,
	// the dashboard) never wait minutes behind a create.
	unlock := s.lockMetadata(ctx, "create")
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if req.GetDistro() == "" || state.Config.ShareUsers && !req.GetShareUsers() && !req.GetIsolated() && len(req.GetShares()) == 0 {
		// Settings fill what the caller left unsaid: the default distro, and
		// share_users unless this VM is isolated or names its own shares.
		req = proto.Clone(req).(*api.CreateMachineRequest)
		req.Distro = cmp.Or(req.GetDistro(), state.Config.DefaultDistro, distro.Default)
		req.ShareUsers = req.GetShareUsers() || state.Config.ShareUsers && !req.GetIsolated() && len(req.GetShares()) == 0
	}
	if req.GetIsolated() && len(req.GetShares()) > 0 {
		return nil, status.Error(codes.InvalidArgument, "an isolated VM cannot have host shares")
	}
	var shares []HostShare
	if !req.GetIsolated() {
		if shares, err = requestedHostShares(req.GetShareUsers(), req.GetShares()); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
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
	var selectedNetwork networkhelper.Network
	namedNetwork := strings.TrimSpace(req.GetNetwork())
	nixos := strings.EqualFold(req.GetDistro(), "nixos")
	if nixos && !s.managedVMCreation() {
		return nil, status.Error(codes.Unavailable, "NixOS creation requires a controller with managed cloud VM support")
	}
	if namedNetwork != "" {
		if req.GetIsolated() {
			return nil, status.Error(codes.FailedPrecondition, "--isolated and --network are mutually exclusive")
		}
		if nixos {
			return nil, status.Error(codes.FailedPrecondition, "named networks are not supported for NixOS guests yet; use the default NAT network or --isolated")
		}
		if req.GetImage() != "" || !s.managedVMCreation() {
			return nil, status.Error(codes.FailedPrecondition, "named networks require a managed image; create the VM without --image")
		}
		selectedNetwork, err = helperNetwork(ctx, namedNetwork)
		if err != nil {
			if status.Code(err) == codes.FailedPrecondition {
				return nil, err
			}
			return nil, status.Errorf(codes.FailedPrecondition, "named network %q is unavailable: %v; configure programs.mach.networking in nix-darwin, then run 'sudo darwin-rebuild switch'", namedNetwork, err)
		}
	}
	name := strings.ToLower(req.GetName())
	if name == "" {
		name = strings.ToLower(req.GetDistro())
		base := name
		for suffix := 2; ; suffix++ {
			_, available := s.pendingCreates[name]
			available = !available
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
	if isProtectedName(name) && !allowProtected {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure cannot be created through the VM API")
	}
	for _, existing := range state.Machines {
		if strings.EqualFold(existing.Config.Name, name) {
			return nil, status.Error(codes.AlreadyExists, "machine already exists")
		}
	}
	if _, pending := s.pendingCreates[name]; pending {
		return nil, status.Error(codes.AlreadyExists, "machine is already being created")
	}
	source := req.GetImage()
	var agent []byte
	managedImage := (source == "" || nixos) && s.managedVMCreation()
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
	if s.pendingCreates == nil {
		s.pendingCreates = map[string]struct{}{}
	}
	s.pendingCreates[name] = struct{}{}
	defer func() {
		// Runs before the unlock defer above: release the reservation and
		// remove a half-made machine under the lock.
		if !locked {
			unlock = s.lockMetadata(ctx, "create cleanup")
			locked = true
		}
		delete(s.pendingCreates, name)
		if !committed {
			_ = os.RemoveAll(directory)
		}
	}()
	if namedNetwork != "" {
		if _, err := allocateMachineNetwork(state, selectedNetwork, id, directory); err != nil {
			return nil, status.Error(status.Code(err), status.Convert(err).Message())
		}
	}
	unlock()
	locked = false

	if managedImage {
		agent, err = machineBundledGuestAgent()
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	if source == "" {
		stepStarted := time.Now()
		s.imageMu.Lock()
		source, err = ensurePreparedImage(ctx, s.root, req.GetDistro())
		s.imageMu.Unlock()
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		lifecycleStep(ctx, "create", "image resolve", stepStarted, "file", source)
	} else if parsed, parseErr := url.Parse(source); parseErr == nil && parsed.Scheme != "" {
		if parsed.Scheme != "https" || parsed.Host == "" {
			return nil, status.Error(codes.InvalidArgument, "--image URL must use https")
		}
		if req.GetImageSha256() == "" {
			return nil, status.Error(codes.InvalidArgument, "--image-sha256 is required with an image URL")
		}
		s.imageMu.Lock()
		source, err = downloadRawImage(ctx, s.root, source, req.GetImageSha256())
		s.imageMu.Unlock()
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	} else if req.GetImageSha256() != "" {
		return nil, status.Error(codes.InvalidArgument, "--image-sha256 requires an https image URL")
	} else if !filepath.IsAbs(source) {
		return nil, status.Error(codes.InvalidArgument, "image path must be absolute")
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
	reportCreatePhase(ctx, api.CreateMachinePhase_CREATE_MACHINE_PHASE_PREPARING_DISK)
	if agent != nil {
		stepStarted := time.Now()
		mac := ""
		if !req.GetIsolated() {
			mac, err = worker.GuestNATMAC(id)
			if err != nil {
				return nil, status.Error(codes.Internal, err.Error())
			}
		}
		var seedErr error
		if namedNetwork != "" {
			marker, markerErr := readMachineNetwork(directory)
			if markerErr != nil {
				seedErr = markerErr
			} else {
				seedErr = createNamedAgentSeed(ctx, directory, id, name, agent, shares, marker.MAC, marker.Address, selectedNetwork)
			}
		} else {
			seedErr = createMachineSeed(ctx, directory, id, name, agent, shares, mac)
		}
		if seedErr != nil {
			return nil, status.Error(codes.Internal, seedErr.Error())
		}
		lifecycleStep(ctx, "create", "seed build", stepStarted, "directory", directory)
	}
	disk := filepath.Join(directory, "disk.raw")
	stepStarted := time.Now()
	if err := createDiskCopy(source, disk); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if expandDisk {
		if err := os.Truncate(disk, int64(diskGiB)*gib); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	lifecycleStep(ctx, "create", "disk copy or clone", stepStarted, "source", source, "destination", disk, "size", diskGiB)
	unlock = s.lockMetadata(ctx, "create commit")
	locked = true
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	fresh, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	machine := legacy.Machine{
		ID: id, Directory: directory, CreatedAt: time.Now().UTC(), State: legacy.RecordedState{Name: "stopped"},
		Config: legacy.MachineConfig{Name: name, Distro: strings.ToLower(req.GetDistro()), Architecture: "aarch64", CPUs: cpus,
			MemoryMiB: memory, DiskGiB: diskGiB, Isolated: req.GetIsolated(), System: allowProtected && isProtectedName(name)},
	}
	data, err := yaml.Marshal(machine)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := writeAtomic(filepath.Join(directory, "machine.yaml"), data, 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	lifecycleStep(ctx, "create", "metadata write", time.Now())
	if fresh.Config.DefaultMachine == "" && !machine.IsSystem() {
		stepStarted := time.Now()
		if err := patchConfigDefault(s.root, name); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
		lifecycleStep(ctx, "create", "default-machine change", stepStarted, "name", name)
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

func (s *server) CloneMachine(ctx context.Context, req *api.CloneMachineRequest) (response *api.CloneMachineResponse, resultErr error) {
	started, finish := lifecycleBegin(ctx, "clone", "source", req.GetSource(), "name", req.GetName())
	defer func() { finish(resultErr) }()
	unlock := s.lockMetadata(ctx, "clone")
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	name := strings.ToLower(req.GetName())
	if !machineName.MatchString(name) {
		return nil, status.Error(codes.InvalidArgument, "machine name must contain only lowercase letters, digits, and internal hyphens")
	}
	if isProtectedName(name) {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure cannot be cloned through the VM API")
	}
	var source *legacy.Machine
	for index := range state.Machines {
		machine := &state.Machines[index]
		if strings.EqualFold(machine.Config.Name, req.GetSource()) || machine.ID == req.GetSource() {
			source = machine
		}
		if strings.EqualFold(machine.Config.Name, name) {
			return nil, status.Error(codes.AlreadyExists, "machine already exists")
		}
	}
	if source == nil {
		return nil, status.Error(codes.NotFound, "source machine not found")
	}
	if source.IsSystem() || isProtectedName(source.Config.Name) {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure cannot be cloned through the VM API")
	}
	if err := checkQuiescent(state); err != nil {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	if s.workers.state(source.ID) != "unknown" {
		return nil, status.Error(codes.FailedPrecondition, "stop the controller-owned worker before cloning the machine")
	}
	machinesRoot, err := filepath.EvalSymlinks(state.Config.MachinesDir)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	sourceInfo, err := os.Lstat(source.Directory)
	if err != nil || !sourceInfo.IsDir() {
		return nil, status.Error(codes.FailedPrecondition, "source machine directory must be a real directory")
	}
	sourceDirectory, err := filepath.EvalSymlinks(source.Directory)
	if err != nil || filepath.Dir(sourceDirectory) != machinesRoot || filepath.Base(sourceDirectory) != source.Config.Name {
		return nil, status.Error(codes.FailedPrecondition, "source machine directory is outside the managed state root")
	}
	marker, markerInfo, err := readRegular(filepath.Join(sourceDirectory, managedDiskMarker))
	if err != nil || string(marker) != source.ID || !markerInfo.IsRegular() {
		return nil, status.Error(codes.FailedPrecondition, "only Go-managed machines can be cloned until legacy guest bootstrap is available")
	}
	capability, capabilityInfo, err := readRegular(filepath.Join(sourceDirectory, cloneCapabilityFile))
	if err != nil || string(capability) != cloneCapability || !capabilityInfo.IsRegular() {
		return nil, status.Error(codes.FailedPrecondition, "source disk has not successfully booted with clone-safe guest identity support")
	}
	sourceDisk := filepath.Join(sourceDirectory, "disk.raw")
	diskInfo, err := os.Lstat(sourceDisk)
	if err != nil || !diskInfo.Mode().IsRegular() || diskInfo.Size() == 0 || diskInfo.Size()%512 != 0 {
		return nil, status.Error(codes.FailedPrecondition, "source disk must be a nonempty aligned regular file")
	}
	shares, err := ReadHostShares(sourceDirectory)
	if err != nil || len(shares) > 0 && source.Config.Isolated {
		return nil, status.Error(codes.FailedPrecondition, "source host-sharing state is inconsistent")
	}
	sourceNetwork, err := networkMarkerForMachine(sourceDirectory)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "inspect source %s: %v", machineNetworkFile, err)
	}
	target := filepath.Join(machinesRoot, name)
	if _, err := os.Lstat(target); err == nil {
		return nil, status.Error(codes.AlreadyExists, "machine directory already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if _, pending := s.pendingCreates[name]; pending {
		return nil, status.Error(codes.AlreadyExists, "machine is already being created")
	}
	lease, err := lockPersistentWorker(s.root, source.ID)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	if err := os.MkdirAll(machinesRoot, 0o700); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	id, err := randomID()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	agent := s.guestAgent
	if agent == nil {
		agent, err = bundledGuestAgent()
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	staging, err := os.MkdirTemp(machinesRoot, ".clone-"+name+"-")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed := false
	defer func() {
		// Runs before the unlock defer above: release the reservation and remove
		// a half-made clone under the lock.
		if !locked {
			unlock = s.lockMetadata(ctx, "clone cleanup")
			locked = true
		}
		delete(s.pendingCreates, name)
		if !committed {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := blockMigrationRollback(s.root, "VM disk clone"); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if s.pendingCreates == nil {
		s.pendingCreates = map[string]struct{}{}
	}
	s.pendingCreates[name] = struct{}{}
	var selectedNetwork networkhelper.Network
	if sourceNetwork != nil {
		selectedNetwork, err = helperNetwork(ctx, sourceNetwork.Name)
		if err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "clone named network %q: %v", sourceNetwork.Name, err)
		}
		if selectedNetwork.Identity != sourceNetwork.Identity {
			return nil, status.Errorf(codes.FailedPrecondition, "source named network %q is orphaned; recreate the source VM with --network NAME", sourceNetwork.Name)
		}
		if _, err := allocateMachineNetwork(state, selectedNetwork, id, staging); err != nil {
			return nil, status.Error(status.Code(err), status.Convert(err).Message())
		}
	}
	// The source lease protects the disk from workers, deletion, and rename;
	// release metadataMu for the clone, seed, capability, metadata, and sync I/O.
	unlock()
	locked = false
	if err := cloneMachineDisk(sourceDisk, filepath.Join(staging, "disk.raw")); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	lifecycleStep(ctx, "clone", "disk clone", started, "source", sourceDisk, "destination", filepath.Join(staging, "disk.raw"))
	networkMAC := ""
	if sourceNetwork == nil && !source.Config.Isolated {
		networkMAC, err = worker.GuestNATMAC(id)
		if err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	var seedErr error
	if sourceNetwork != nil {
		marker, markerErr := readMachineNetwork(staging)
		if markerErr != nil {
			seedErr = markerErr
		} else {
			seedErr = createNamedAgentSeed(ctx, staging, id, name, agent, shares, marker.MAC, marker.Address, selectedNetwork)
		}
	} else {
		seedErr = createMachineSeed(ctx, staging, id, name, agent, shares, networkMAC)
	}
	if seedErr != nil {
		return nil, status.Error(codes.Internal, seedErr.Error())
	}
	if err := atomicWrite(filepath.Join(staging, cloneCapabilityFile), []byte(cloneCapability), 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	clone := *source
	clone.ID = id
	clone.Directory = target
	clone.CreatedAt = time.Now().UTC()
	clone.Config.Name = name
	clone.Config.System = false
	clone.State = legacy.RecordedState{Name: "stopped"}
	clone.IPAddress = netip.Addr{}
	clone.PID = 0
	data, err := yaml.Marshal(clone)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := writeAtomic(filepath.Join(staging, "machine.yaml"), data, 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := syncDir(staging); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	unlock = s.lockMetadata(ctx, "clone commit")
	locked = true
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	fresh, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	for _, machine := range fresh.Machines {
		// Load may see the staging copy through an unresolved root
		// (/tmp vs /private/tmp); its base name is unique.
		if filepath.Base(machine.Directory) != filepath.Base(staging) && strings.EqualFold(machine.Config.Name, name) {
			return nil, status.Error(codes.AlreadyExists, "machine already exists")
		}
	}
	if _, err := os.Lstat(target); err == nil {
		return nil, status.Error(codes.AlreadyExists, "machine directory already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := os.Rename(staging, target); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := syncDir(machinesRoot); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed = true
	return &api.CloneMachineResponse{Operation: &api.Operation{Resource: name, State: "stopped"}}, nil
}

// RenameMachine changes a stopped machine's name while keeping its ID. The
// descriptor and directory are updated together and rolled back on failure.
func (s *server) RenameMachine(ctx context.Context, req *api.RenameMachineRequest) (response *api.RenameMachineResponse, resultErr error) {
	_, finish := lifecycleBegin(ctx, "rename", "name", req.GetName(), "new_name", req.GetNewName())
	defer func() { finish(resultErr) }()
	unlock := s.lockMetadata(ctx, "rename")
	defer unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	name := strings.ToLower(req.GetNewName())
	if !machineName.MatchString(name) {
		return nil, status.Error(codes.InvalidArgument, "machine name must contain only lowercase letters, digits, and internal hyphens")
	}
	if isProtectedName(name) {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure names cannot be used through the VM API")
	}
	var source *legacy.Machine
	for index := range state.Machines {
		machine := &state.Machines[index]
		if strings.EqualFold(machine.Config.Name, req.GetName()) || machine.ID == req.GetName() {
			source = machine
		}
		if strings.EqualFold(machine.Config.Name, name) {
			return nil, status.Error(codes.AlreadyExists, "machine already exists")
		}
	}
	if source == nil {
		return nil, status.Error(codes.NotFound, "machine not found")
	}
	if source.IsSystem() || isProtectedName(source.Config.Name) {
		return nil, status.Error(codes.FailedPrecondition, "protected infrastructure cannot be renamed through the VM API")
	}
	if err := checkQuiescent(state); err != nil {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	if s.workers.state(source.ID) != "unknown" {
		return nil, status.Error(codes.FailedPrecondition, "stop the machine before renaming it")
	}
	machinesRoot, err := filepath.EvalSymlinks(state.Config.MachinesDir)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	info, err := os.Lstat(source.Directory)
	if err != nil || !info.IsDir() {
		return nil, status.Error(codes.FailedPrecondition, "machine directory must be a real directory")
	}
	directory, err := filepath.EvalSymlinks(source.Directory)
	if err != nil || filepath.Dir(directory) != machinesRoot {
		return nil, status.Error(codes.FailedPrecondition, "machine directory is outside the managed state root")
	}
	lease, err := lockPersistentWorker(s.root, source.ID)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	target := filepath.Join(machinesRoot, name)
	if _, err := os.Lstat(target); err == nil {
		return nil, status.Error(codes.AlreadyExists, "machine directory already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := blockMigrationRollback(s.root, "VM rename"); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	descriptor := filepath.Join(directory, "machine.yaml")
	previous, mode, readErr := readRegular(descriptor)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, status.Error(codes.FailedPrecondition, readErr.Error())
	}
	restore := func() {
		if readErr != nil {
			_ = os.Remove(descriptor)
		} else {
			_ = writeAtomic(descriptor, previous, mode.Perm())
		}
	}
	renamed := *source
	renamed.Config.Name = name
	data, err := yaml.Marshal(renamed)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := writeAtomic(descriptor, data, 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	lifecycleStep(ctx, "rename", "metadata write", time.Now(), "path", descriptor)
	if err := os.Rename(directory, target); err != nil {
		restore()
		return nil, status.Error(codes.Internal, err.Error())
	}
	if state.Config.DefaultMachine != "" && strings.EqualFold(state.Config.DefaultMachine, source.Config.Name) {
		if err := patchConfigDefault(s.root, name); err != nil {
			_ = os.Rename(target, directory)
			restore()
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	_ = syncDir(machinesRoot)
	return &api.RenameMachineResponse{Operation: &api.Operation{Resource: name, State: "stopped"}}, nil
}

func (s *server) DeleteMachine(ctx context.Context, req *api.DeleteMachineRequest) (response *api.DeleteMachineResponse, resultErr error) {
	_, finish := lifecycleBegin(ctx, "delete", "name", req.GetName())
	defer func() { finish(resultErr) }()
	unlock := s.lockMetadata(ctx, "delete")
	defer unlock()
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
	if err := blockMigrationRollback(s.root, "VM disk deletion"); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := os.RemoveAll(directory); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	s.removeRestoreVM(target.ID)
	lifecycleStep(ctx, "delete", "machine directory removal", time.Now(), "directory", directory)
	if state.Config.DefaultMachine == target.Config.Name {
		if err := patchConfigDefault(s.root, ""); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	return &api.DeleteMachineResponse{Operation: &api.Operation{Resource: target.Config.Name, State: "deleted"}}, nil
}

func (s *server) SetDefaultMachine(ctx context.Context, req *api.SetDefaultMachineRequest) (*api.SetDefaultMachineResponse, error) {
	unlock := s.lockMetadata(ctx, "set default")
	defer unlock()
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

// createDiskCopy is the create path's disk copy; tests replace it to hold a
// create in its unlocked phase.
var createDiskCopy = cloneOrCopy
var cloneMachineDisk = cloneOrCopy

var createMachineSeed = createAgentSeed

var machineBundledGuestAgent = bundledGuestAgent

func cloneOrCopy(source, target string) error {
	if err := worker.CloneDisk(source, target); err == nil {
		// A clone keeps the source mode, and images from the Nix store are
		// read-only; the VM disk must be private and writable.
		return os.Chmod(target, 0o600)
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
