package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/worker"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type machineDiskMetadata struct {
	Schema       int    `json:"schema"`
	Distro       string `json:"distro"`
	Architecture string `json:"architecture"`
	CPUs         uint32 `json:"cpus"`
	MemoryMiB    uint64 `json:"memory_mib"`
	DiskGiB      uint64 `json:"disk_gib"`
	Isolated     bool   `json:"isolated"`
}

type legacyMachineDiskMetadata struct {
	Distro    string `json:"distro"`
	CPUs      uint32 `json:"cpus"`
	MemoryMiB uint64 `json:"memory_mb"`
	DiskGiB   uint64 `json:"disk_gb"`
	Arch      string `json:"arch"`
}

var createMachineImportSeed = createAgentSeed
var exportCopyDisk = copyOpenFile
var importCopyDisk = copyOpenFile

func (s *server) ExportMachine(ctx context.Context, req *api.ExportMachineRequest) (response *api.ExportMachineResponse, resultErr error) {
	_, finish := lifecycleBegin(ctx, "export", "name", req.GetName(), "destination", req.GetDestination())
	defer func() { finish(resultErr) }()
	unlock := s.lockMetadata(ctx, "export")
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
	machine := findUserMachine(state, req.GetName())
	if machine == nil {
		return nil, status.Error(codes.NotFound, "machine not found")
	}
	if err := checkQuiescent(state); err != nil {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	if s.workers.state(machine.ID) != "unknown" {
		return nil, status.Error(codes.FailedPrecondition, "stop the machine before exporting it")
	}
	lease, err := lockPersistentWorker(s.root, machine.ID)
	if err != nil {
		return nil, err
	}
	defer lease.Close()

	source, sourceIdentity, err := openManagedMachineDisk(state, machine)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	defer source.Close()
	destination, parent, err := externalDestination(req.GetDestination(), s.root, state.Config.MachinesDir)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	metadataPath := destination + ".mach-meta"
	for _, path := range []string{destination, metadataPath} {
		if _, err := os.Lstat(path); err == nil {
			return nil, status.Error(codes.AlreadyExists, path+" already exists")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}

	// The source lease protects the disk from workers, deletion, and rename;
	// metadata reads and the destination check are complete, so copy/digest and
	// sidecar writes can run without blocking metadata readers.
	unlock()
	locked = false

	temporary, err := os.CreateTemp(parent, ".mach-export-*")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	temporaryPath := temporary.Name()
	_ = temporary.Close()
	_ = os.Remove(temporaryPath)
	defer os.Remove(temporaryPath)
	copiedDigest, err := exportCopyDisk(ctx, source, temporaryPath)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	lifecycleStep(ctx, "export", "disk copy", time.Now(), "source", source.Name(), "destination", destination)
	if !sameFileIdentity(sourceIdentity, fileIdentityOf(tolerateStat(source))) {
		return nil, status.Error(codes.Aborted, "machine disk changed while it was exported")
	}
	destinationDigest, err := digestFile(ctx, temporaryPath)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if destinationDigest != copiedDigest {
		return nil, status.Error(codes.DataLoss, "exported disk digest differs from its source")
	}
	if err := os.Link(temporaryPath, destination); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, status.Error(codes.AlreadyExists, "export destination already exists")
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed := false
	metadataCreated := false
	defer func() {
		if !committed {
			_ = os.Remove(destination)
			if metadataCreated {
				_ = os.Remove(metadataPath)
			}
		}
	}()
	metadata := machineDiskMetadata{Schema: 1, Distro: machine.Config.Distro, Architecture: machine.Config.Architecture,
		CPUs: machine.Config.CPUs, MemoryMiB: machine.Config.MemoryMiB, DiskGiB: machine.Config.DiskGiB, Isolated: machine.Config.Isolated}
	encoded, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := writeExclusive(metadataPath, append(encoded, '\n'), 0o600); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, status.Error(codes.AlreadyExists, "export metadata destination already exists")
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	metadataCreated = true
	lifecycleStep(ctx, "export", "metadata write", time.Now(), "path", metadataPath)
	if err := syncDir(parent); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed = true
	return &api.ExportMachineResponse{Operation: &api.Operation{Resource: machine.Config.Name, State: "exported"}}, nil
}

func (s *server) ImportMachine(ctx context.Context, req *api.ImportMachineRequest) (response *api.ImportMachineResponse, resultErr error) {
	_, finish := lifecycleBegin(ctx, "import", "name", req.GetName(), "source", req.GetSource())
	defer func() { finish(resultErr) }()
	unlock := s.lockMetadata(ctx, "import")
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	name := strings.ToLower(req.GetName())
	if !machineName.MatchString(name) || isProtectedName(name) {
		return nil, status.Error(codes.InvalidArgument, "machine name must contain only lowercase letters, digits, and internal hyphens")
	}
	shares, err := requestedHostShares(req.GetShareUsers(), req.GetShares())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err := checkQuiescent(state); err != nil {
		return nil, status.Error(codes.Aborted, err.Error())
	}
	machinesRoot, err := machineDirectoryRoot(state.Config.MachinesDir)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	source, sourceIdentity, canonicalSource, err := openExternalDisk(req.GetSource(), s.root, machinesRoot)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	defer source.Close()
	if aliasesManagedDisk(state, sourceIdentity) {
		return nil, status.Error(codes.InvalidArgument, "import source aliases a managed machine disk")
	}
	for _, machine := range state.Machines {
		if strings.EqualFold(machine.Config.Name, name) {
			return nil, status.Error(codes.AlreadyExists, "machine already exists")
		}
	}
	metadata, err := readMachineDiskMetadata(canonicalSource + ".mach-meta")
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if metadata.Distro == "" {
		metadata.Distro = "custom"
	}
	if metadata.Architecture == "" {
		metadata.Architecture = "aarch64"
	}
	if !strings.EqualFold(metadata.Architecture, "aarch64") && !strings.EqualFold(metadata.Architecture, "arm64") {
		return nil, status.Error(codes.InvalidArgument, "only arm64 VM disks can be imported")
	}
	if !machineName.MatchString(strings.ToLower(metadata.Distro)) {
		return nil, status.Error(codes.InvalidArgument, "import metadata contains an invalid distribution")
	}
	metadata.CPUs = firstNonzero32(metadata.CPUs, state.Config.DefaultCPUs, 2)
	metadata.MemoryMiB = firstNonzero(metadata.MemoryMiB, state.Config.DefaultMemoryMiB, state.Config.DefaultMemoryMB, 2048)
	minimumDiskGiB := uint64((sourceIdentity.size-1)/(1<<30)) + 1
	metadata.DiskGiB = max(firstNonzero(metadata.DiskGiB, state.Config.DefaultDiskGiB, state.Config.DefaultDiskGB), minimumDiskGiB)
	if metadata.MemoryMiB > math.MaxUint64>>20 || metadata.DiskGiB > math.MaxInt64>>30 {
		return nil, status.Error(codes.InvalidArgument, "import metadata resource size is too large")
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
	id, err := randomID()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	staging, err := os.MkdirTemp(machinesRoot, ".vm-import-")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed := false
	defer func() {
		// Runs before the unlock defer above: release the reservation and remove
		// a half-made import under the lock.
		if !locked {
			unlock = s.lockMetadata(ctx, "import cleanup")
			locked = true
		}
		delete(s.pendingCreates, name)
		if !committed {
			_ = os.RemoveAll(staging)
		}
	}()
	if s.pendingCreates == nil {
		s.pendingCreates = map[string]struct{}{}
	}
	s.pendingCreates[name] = struct{}{}
	// The source is held open and fully validated, and the target name is
	// reserved; release metadataMu for digest, copy, seed, and metadata I/O.
	unlock()
	locked = false
	destinationDisk := filepath.Join(staging, "disk.raw")
	sourceDigest, err := digestOpenFile(ctx, source)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	copiedDigest, err := importCopyDisk(ctx, source, destinationDisk)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	lifecycleStep(ctx, "import", "disk copy", time.Now(), "source", canonicalSource, "destination", destinationDisk)
	if copiedDigest != sourceDigest || !sameFileIdentity(sourceIdentity, fileIdentityOf(tolerateStat(source))) {
		return nil, status.Error(codes.Aborted, "import source disk changed while it was copied")
	}
	destinationDigest, err := digestFile(ctx, destinationDisk)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if destinationDigest != copiedDigest {
		return nil, status.Error(codes.DataLoss, "imported disk digest differs from its source")
	}
	if err := os.Truncate(destinationDisk, int64(metadata.DiskGiB)<<30); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	agent := s.guestAgent
	if agent == nil {
		agent, err = bundledGuestAgent()
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	mac := ""
	if len(shares) > 0 {
		mac, err = worker.GuestNATMAC(id)
		if err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	if err := createMachineImportSeed(ctx, staging, id, name, agent, shares, mac); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	lifecycleStep(ctx, "import", "seed build", time.Now(), "directory", staging)
	imported := legacy.Machine{ID: id, Directory: target, CreatedAt: time.Now().UTC(), State: legacy.RecordedState{Name: "stopped"},
		Config: legacy.MachineConfig{Name: name, Distro: strings.ToLower(metadata.Distro), Architecture: "aarch64", CPUs: metadata.CPUs,
			MemoryMiB: metadata.MemoryMiB, DiskGiB: metadata.DiskGiB, Isolated: len(shares) == 0}, IPAddress: netip.Addr{}}
	encoded, err := yaml.Marshal(imported)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := writeAtomic(filepath.Join(staging, "machine.yaml"), encoded, 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	lifecycleStep(ctx, "import", "metadata write", time.Now(), "directory", staging)
	if err := syncDir(staging); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	unlock = s.lockMetadata(ctx, "import commit")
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
	if err := blockMigrationRollback(s.root, "VM disk import"); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := os.Rename(staging, target); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := syncDir(machinesRoot); err != nil {
		_ = os.RemoveAll(target)
		return nil, status.Error(codes.Internal, err.Error())
	}
	if fresh.Config.DefaultMachine == "" {
		if err := patchConfigDefault(s.root, name); err != nil {
			committed = true
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	committed = true
	return &api.ImportMachineResponse{Operation: &api.Operation{Resource: name, State: "imported"}}, nil
}

func findUserMachine(state legacy.State, query string) *legacy.Machine {
	for index := range state.Machines {
		machine := &state.Machines[index]
		if !machine.IsSystem() && (strings.EqualFold(machine.Config.Name, query) || machine.ID == query) {
			return machine
		}
	}
	return nil
}

func openManagedMachineDisk(state legacy.State, machine *legacy.Machine) (*os.File, importFileIdentity, error) {
	machinesRoot, err := filepath.EvalSymlinks(state.Config.MachinesDir)
	if err != nil {
		return nil, importFileIdentity{}, err
	}
	info, err := os.Lstat(machine.Directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, importFileIdentity{}, errors.New("machine directory must be a real directory")
	}
	directory, err := filepath.EvalSymlinks(machine.Directory)
	if err != nil || filepath.Dir(directory) != machinesRoot || filepath.Base(directory) != machine.Config.Name {
		return nil, importFileIdentity{}, errors.New("machine directory is outside the managed state root")
	}
	handle, err := os.Open(directory)
	if err != nil {
		return nil, importFileIdentity{}, err
	}
	defer handle.Close()
	disk, err := openatRegular(int(handle.Fd()), "disk.raw")
	if err != nil {
		return nil, importFileIdentity{}, err
	}
	info, err = disk.Stat()
	if err != nil || info.Size() == 0 || info.Size()%512 != 0 {
		disk.Close()
		return nil, importFileIdentity{}, errors.New("machine disk must be a nonempty aligned regular file")
	}
	return disk, fileIdentityOf(info), nil
}

func openExternalDisk(path string, ownedRoots ...string) (*os.File, importFileIdentity, string, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, importFileIdentity{}, "", errors.New("import source must be a clean absolute path")
	}
	parent, err := canonicalDirectory(filepath.Dir(path))
	if err != nil {
		return nil, importFileIdentity{}, "", errors.New("import source parent must be a real directory")
	}
	handle, err := os.Open(parent)
	if err != nil {
		return nil, importFileIdentity{}, "", err
	}
	defer handle.Close()
	file, err := openatRegular(int(handle.Fd()), filepath.Base(path))
	if err != nil {
		return nil, importFileIdentity{}, "", errors.New("import source must be a nonempty aligned regular file")
	}
	info, err := file.Stat()
	if err != nil || info.Size() == 0 || info.Size()%512 != 0 {
		file.Close()
		return nil, importFileIdentity{}, "", errors.New("import source must be a nonempty aligned regular file")
	}
	canonical := filepath.Join(parent, filepath.Base(path))
	for _, root := range ownedRoots {
		canonicalRoot, err := filepath.EvalSymlinks(root)
		if err != nil || pathsOverlap(canonicalRoot, canonical) {
			file.Close()
			return nil, importFileIdentity{}, "", errors.New("import source must be outside Mach-owned state")
		}
	}
	return file, fileIdentityOf(info), canonical, nil
}

func externalDestination(path string, ownedRoots ...string) (string, string, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", "", errors.New("export destination must be a clean absolute path")
	}
	parent, err := canonicalDirectory(filepath.Dir(path))
	if err != nil {
		return "", "", errors.New("export destination parent must be a real directory")
	}
	destination := filepath.Join(parent, filepath.Base(path))
	for _, root := range ownedRoots {
		canonicalRoot, err := filepath.EvalSymlinks(root)
		if err != nil || pathsOverlap(canonicalRoot, destination) {
			return "", "", errors.New("export destination must be outside Mach-owned state")
		}
	}
	return destination, parent, nil
}

func readMachineDiskMetadata(path string) (machineDiskMetadata, error) {
	parent, err := canonicalDirectory(filepath.Dir(path))
	if err != nil {
		return machineDiskMetadata{}, fmt.Errorf("read import metadata: %w", err)
	}
	directory, err := os.Open(parent)
	if err != nil {
		return machineDiskMetadata{}, fmt.Errorf("read import metadata: %w", err)
	}
	defer directory.Close()
	file, err := openatRegular(int(directory.Fd()), filepath.Base(path))
	if errors.Is(err, os.ErrNotExist) {
		return machineDiskMetadata{}, nil
	}
	if err != nil {
		return machineDiskMetadata{}, fmt.Errorf("read import metadata: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil {
		return machineDiskMetadata{}, fmt.Errorf("read import metadata: %w", err)
	}
	if len(data) > 64<<10 {
		return machineDiskMetadata{}, errors.New("import metadata is too large")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return machineDiskMetadata{}, errors.New("import metadata is invalid")
	}
	var metadata machineDiskMetadata
	if _, modern := fields["schema"]; modern {
		if err := json.Unmarshal(data, &metadata); err != nil || metadata.Schema != 1 {
			return machineDiskMetadata{}, errors.New("import metadata must use schema 1")
		}
		return metadata, nil
	}
	var legacy legacyMachineDiskMetadata
	if err := json.Unmarshal(data, &legacy); err != nil {
		return machineDiskMetadata{}, errors.New("legacy import metadata is invalid")
	}
	return machineDiskMetadata{Schema: 1, Distro: legacy.Distro, Architecture: legacy.Arch,
		CPUs: legacy.CPUs, MemoryMiB: legacy.MemoryMiB, DiskGiB: legacy.DiskGiB}, nil
}

func machineDirectoryRoot(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("machines directory must be a clean absolute path")
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("machines directory must be a real directory")
	}
	return filepath.EvalSymlinks(path)
}

func aliasesManagedDisk(state legacy.State, source importFileIdentity) bool {
	for _, machine := range state.Machines {
		info, err := os.Stat(filepath.Join(machine.Directory, "disk.raw"))
		if err != nil {
			continue
		}
		identity := fileIdentityOf(info)
		if source.device == identity.device && source.inode == identity.inode {
			return true
		}
	}
	return false
}

func writeExclusive(path string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func canonicalDirectory(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("not a real directory")
	}
	return resolved, nil
}

func firstNonzero(values ...uint64) uint64 {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}

func firstNonzero32(values ...uint32) uint32 {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}
