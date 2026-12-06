package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"github.com/m0tay/mach/internal/worker"
	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const dockerImportProvenanceFile = "docker-import-provenance.json"

var createDockerImportSeed = createAgentSeed

var cloneOpenFile = func(source *os.File, target string) error {
	return unix.Fclonefileat(int(source.Fd()), unix.AT_FDCWD, target, 0)
}

type dockerImportProvenance struct {
	Schema                 int    `json:"schema"`
	SourceCanonicalPath    string `json:"source_canonical_path"`
	SourceDescriptorName   string `json:"source_descriptor_name"`
	SourceDescriptorSHA256 string `json:"source_descriptor_sha256"`
	SourceDiskSHA256       string `json:"source_disk_sha256"`
	DestinationID          string `json:"destination_id"`
	DestinationDiskSHA256  string `json:"destination_disk_sha256"`
}

// ImportDocker imports stopped legacy Docker infrastructure through a
// copy-only boundary. The source directory and disk are never modified.
func (s *server) ImportDocker(ctx context.Context, req *api.ImportDockerRequest) (*api.ImportDockerResponse, error) {
	unlock := s.lockMetadata(ctx, "docker import")
	defer unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	source := req.GetSourceMachineDirectory()
	if source == "" || !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return nil, status.Error(codes.InvalidArgument, "Docker import source must be a clean absolute machine directory")
	}
	canonicalSource, err := realDirectoryWithoutSymlinks(source)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if pathsOverlap(root, canonicalSource) {
		return nil, status.Error(codes.InvalidArgument, "Docker import source and destination state roots overlap")
	}

	state, err := legacy.Load(s.root)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	for _, machine := range state.Machines {
		name := strings.ToLower(machine.Config.Name)
		if name == "mach-system" || name == "mach-docker" {
			return nil, status.Error(codes.AlreadyExists, "Docker compatibility infrastructure already exists")
		}
	}
	sourceHandle, err := openDockerImportSource(canonicalSource)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	defer sourceHandle.close()
	descriptor, descriptorName, descriptorBytes := sourceHandle.machine, sourceHandle.descriptorName, sourceHandle.descriptorBytes
	name := strings.ToLower(descriptor.Config.Name)
	if name != "mach-system" && name != "mach-docker" || !descriptor.IsSystem() {
		return nil, status.Error(codes.InvalidArgument, "Docker import source must describe protected mach-system or mach-docker infrastructure")
	}
	if err := ensureDockerImportStopped(sourceHandle, descriptor); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	sourceDiskDigest, err := digestOpenFile(ctx, sourceHandle.disk)
	if err != nil {
		return nil, dockerImportError(codes.Internal, err)
	}

	machinesRoot, err := safeImportMachinesRoot(root, state.Config.MachinesDir)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	target := filepath.Join(machinesRoot, name)
	if _, err := os.Lstat(target); err == nil {
		return nil, status.Error(codes.AlreadyExists, "protected machine directory already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, status.Error(codes.Internal, err.Error())
	}
	id, err := randomID()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	staging, err := os.MkdirTemp(machinesRoot, ".docker-import-")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(staging)
		}
	}()
	destinationDisk := filepath.Join(staging, "disk.raw")
	copiedDigest, err := copyOpenFile(ctx, sourceHandle.disk, destinationDisk)
	if err != nil {
		return nil, dockerImportError(codes.Internal, err)
	}
	if copiedDigest != sourceDiskDigest || !sameFileIdentity(sourceHandle.diskIdentity, fileIdentityOf(tolerateStat(sourceHandle.disk))) {
		return nil, status.Error(codes.Aborted, "Docker import source disk changed while it was copied")
	}
	destinationDiskDigest, err := digestFile(ctx, destinationDisk)
	if err != nil {
		return nil, dockerImportError(codes.Internal, err)
	}
	if destinationDiskDigest != sourceDiskDigest {
		return nil, status.Error(codes.DataLoss, "imported Docker disk digest differs from its source")
	}
	if sourceHandle.efi != nil {
		destinationEFI := filepath.Join(staging, "efi_vars.bin")
		copiedEFIDigest, err := copyOpenFile(ctx, sourceHandle.efi, destinationEFI)
		if err != nil {
			return nil, dockerImportError(codes.Internal, err)
		}
		if !sameFileIdentity(sourceHandle.efiIdentity, fileIdentityOf(tolerateStat(sourceHandle.efi))) {
			return nil, status.Error(codes.Aborted, "Docker import source EFI state changed while it was copied")
		}
		destinationEFIDigest, err := digestFile(ctx, destinationEFI)
		if err != nil {
			return nil, dockerImportError(codes.Internal, err)
		}
		if destinationEFIDigest != copiedEFIDigest {
			return nil, status.Error(codes.DataLoss, "imported Docker EFI state differs from its source")
		}
	}
	agent := s.guestAgent
	if agent == nil {
		agent, err = bundledGuestAgent()
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	mac, err := worker.GuestNATMAC(id)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := createDockerImportSeed(ctx, staging, id, name, agent, false, mac); err != nil {
		return nil, dockerImportError(codes.Internal, err)
	}
	imported := descriptor
	imported.ID = id
	imported.Directory = target
	imported.Config.Name = name
	imported.Config.System = true
	imported.State = legacy.RecordedState{Name: "stopped"}
	imported.PID = 0
	imported.IPAddress = netip.Addr{}
	imported.CreatedAt = time.Now().UTC()
	encoded, err := yaml.Marshal(imported)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := writeAtomic(filepath.Join(staging, "machine.yaml"), encoded, 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	provenance := dockerImportProvenance{
		Schema: 1, SourceCanonicalPath: canonicalSource,
		SourceDescriptorName: descriptorName, SourceDescriptorSHA256: digestBytes(descriptorBytes), SourceDiskSHA256: sourceDiskDigest,
		DestinationID: id, DestinationDiskSHA256: destinationDiskDigest,
	}
	provenanceBytes, err := json.MarshalIndent(provenance, "", "  ")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := atomicWrite(filepath.Join(staging, dockerImportProvenanceFile), append(provenanceBytes, '\n'), 0o600); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := syncDir(staging); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := os.Rename(staging, target); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := syncDir(machinesRoot); err != nil {
		_ = os.RemoveAll(target)
		_ = syncDir(machinesRoot)
		return nil, status.Error(codes.Internal, err.Error())
	}
	committed = true
	return &api.ImportDockerResponse{Operation: &api.Operation{Resource: name, State: "imported"}}, nil
}

func readDockerImportDescriptor(directory string) (legacy.Machine, string, []byte, error) {
	for _, candidate := range []struct {
		name string
		json bool
	}{{"machine.yaml", false}, {"machine.json", true}} {
		path := filepath.Join(directory, candidate.name)
		data, _, err := readRegular(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return legacy.Machine{}, "", nil, err
		}
		var machine legacy.Machine
		if candidate.json {
			err = json.Unmarshal(data, &machine)
		} else {
			err = yaml.Unmarshal(data, &machine)
		}
		if err != nil {
			return legacy.Machine{}, "", nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if machine.ID == "" || machine.Config.Name == "" || machine.State.Name == "" {
			return legacy.Machine{}, "", nil, errors.New("Docker import descriptor is incomplete")
		}
		return machine, candidate.name, data, nil
	}
	return legacy.Machine{}, "", nil, errors.New("Docker import source has no machine descriptor")
}

type importFileIdentity struct {
	device  uint64
	inode   uint64
	size    int64
	modTime int64
}

type dockerImportSource struct {
	directory       *os.File
	disk            *os.File
	diskIdentity    importFileIdentity
	efi             *os.File
	efiIdentity     importFileIdentity
	machine         legacy.Machine
	descriptorName  string
	descriptorBytes []byte
}

func (s *dockerImportSource) close() {
	if s.disk != nil {
		_ = s.disk.Close()
	}
	if s.efi != nil {
		_ = s.efi.Close()
	}
	if s.directory != nil {
		_ = s.directory.Close()
	}
}

func openDockerImportSource(path string) (*dockerImportSource, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("Docker import source must be a real directory")
	}
	directoryFD, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open Docker import source directory: %w", err)
	}
	directory := os.NewFile(uintptr(directoryFD), "docker-import-source")
	after, err := directory.Stat()
	if err != nil || !sameFileIdentity(fileIdentityOf(before), fileIdentityOf(after)) {
		directory.Close()
		return nil, errors.New("Docker import source directory changed while it was opened")
	}
	result := &dockerImportSource{directory: directory}
	for _, name := range []string{"machine.yaml", "machine.json"} {
		file, openErr := openatRegular(directoryFD, name)
		if errors.Is(openErr, os.ErrNotExist) {
			continue
		}
		if openErr != nil {
			result.close()
			return nil, openErr
		}
		descriptorInfo, statErr := file.Stat()
		if statErr != nil {
			file.Close()
			result.close()
			return nil, errors.New("Docker import descriptor is unreadable")
		}
		descriptorIdentity := fileIdentityOf(descriptorInfo)
		data, readErr := io.ReadAll(io.LimitReader(file, 4<<20+1))
		afterInfo, afterErr := file.Stat()
		file.Close()
		if readErr != nil || len(data) > 4<<20 {
			result.close()
			return nil, errors.New("Docker import descriptor is unreadable or too large")
		}
		if afterErr != nil || !sameFileIdentity(descriptorIdentity, fileIdentityOf(afterInfo)) {
			result.close()
			return nil, errors.New("Docker import descriptor changed while it was read")
		}
		result.descriptorName, result.descriptorBytes = name, data
		if name == "machine.json" {
			err = json.Unmarshal(data, &result.machine)
		} else {
			err = yaml.Unmarshal(data, &result.machine)
		}
		if err != nil {
			result.close()
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		break
	}
	if result.descriptorName != "machine.yaml" && result.descriptorName != "machine.json" {
		result.close()
		return nil, errors.New("Docker import source has no machine descriptor")
	}
	if result.machine.ID == "" || result.machine.Config.Name == "" || result.machine.State.Name == "" {
		result.close()
		return nil, errors.New("Docker import descriptor is incomplete")
	}
	result.disk, err = openatRegular(directoryFD, "disk.raw")
	if err != nil {
		result.close()
		return nil, fmt.Errorf("open Docker import disk: %w", err)
	}
	diskInfo, err := result.disk.Stat()
	if err != nil || diskInfo.Size() == 0 || diskInfo.Size()%512 != 0 {
		result.close()
		return nil, errors.New("Docker import disk must be a nonempty aligned regular file")
	}
	result.diskIdentity = fileIdentityOf(diskInfo)
	result.efi, err = openatRegular(directoryFD, "efi_vars.bin")
	if errors.Is(err, os.ErrNotExist) {
		result.efi = nil
	} else if err != nil {
		result.close()
		return nil, fmt.Errorf("open Docker import EFI state: %w", err)
	} else {
		efiInfo, statErr := result.efi.Stat()
		if statErr != nil || efiInfo.Size() == 0 {
			result.close()
			return nil, errors.New("Docker import EFI state must be a nonempty regular file")
		}
		result.efiIdentity = fileIdentityOf(efiInfo)
	}
	return result, nil
}

func openatRegular(directoryFD int, name string) (*os.File, error) {
	fd, err := unix.Openat(directoryFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("Docker import source entry must be a regular file")
	}
	return file, nil
}

func fileIdentityOf(info os.FileInfo) importFileIdentity {
	if info == nil {
		return importFileIdentity{}
	}
	identity := importFileIdentity{size: info.Size(), modTime: info.ModTime().UnixNano()}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		identity.device, identity.inode = uint64(stat.Dev), uint64(stat.Ino)
	}
	return identity
}

func tolerateStat(file *os.File) os.FileInfo {
	info, _ := file.Stat()
	return info
}

func sameFileIdentity(first, second importFileIdentity) bool {
	return first == second && first.inode != 0
}

func copyOpenFile(ctx context.Context, source *os.File, target string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := os.Lstat(target); err == nil {
		return "", os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := cloneOpenFile(source, target); err == nil {
		digest, digestErr := digestFile(ctx, target)
		if digestErr != nil {
			_ = os.Remove(target)
		}
		return digest, digestErr
	} else if !errors.Is(err, unix.EXDEV) && !errors.Is(err, unix.ENOTSUP) && !errors.Is(err, unix.EOPNOTSUPP) {
		return "", err
	}

	destination, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = destination.Close()
			_ = os.Remove(target)
		}
	}()

	digest, err := sparseCopyOpenFile(ctx, source, destination)
	if err != nil {
		return "", err
	}
	if err := errors.Join(destination.Sync(), destination.Close()); err != nil {
		return "", err
	}
	complete = true
	return digest, nil
}

func sparseCopyOpenFile(ctx context.Context, source, destination *os.File) (string, error) {
	info, err := source.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() < 0 {
		return "", errors.New("source file has a negative size")
	}
	hash := sha256.New()
	buffer := make([]byte, 1<<20)
	zeroes := make([]byte, 1<<20)
	offset := int64(0)
	for offset < info.Size() {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		data, err := unix.Seek(int(source.Fd()), offset, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			if err := hashZeroRange(ctx, hash, info.Size()-offset, zeroes); err != nil {
				return "", err
			}
			offset = info.Size()
			break
		}
		if err != nil {
			return "", err
		}
		if data < offset || data > info.Size() {
			return "", errors.New("source file returned an invalid data range")
		}
		if data > offset {
			if err := hashZeroRange(ctx, hash, data-offset, zeroes); err != nil {
				return "", err
			}
		}
		hole, err := unix.Seek(int(source.Fd()), data, unix.SEEK_HOLE)
		if err != nil {
			return "", err
		}
		if hole <= data || hole > info.Size() {
			return "", errors.New("source file returned an invalid hole range")
		}
		if err := copyDataRange(ctx, source, destination, data, hole, hash, buffer); err != nil {
			return "", err
		}
		offset = hole
	}
	if err := unix.Ftruncate(int(destination.Fd()), info.Size()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashZeroRange(ctx context.Context, hash io.Writer, length int64, zeroes []byte) error {
	for length > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := int64(len(zeroes))
		if n > length {
			n = length
		}
		if _, err := hash.Write(zeroes[:n]); err != nil {
			return err
		}
		length -= n
	}
	return nil
}

func copyDataRange(ctx context.Context, source, destination *os.File, start, end int64, hash io.Writer, buffer []byte) error {
	for offset := start; offset < end; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := end - offset
		if n > int64(len(buffer)) {
			n = int64(len(buffer))
		}
		read, err := source.ReadAt(buffer[:n], offset)
		if read > 0 {
			written, writeErr := destination.WriteAt(buffer[:read], offset)
			if writeErr != nil {
				return writeErr
			}
			if written != read {
				return io.ErrShortWrite
			}
			if _, err := hash.Write(buffer[:read]); err != nil {
				return err
			}
			offset += int64(read)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && offset == end {
				return nil
			}
			return err
		}
		if read != int(n) {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

func ensureDockerImportStopped(source *dockerImportSource, machine legacy.Machine) error {
	if !strings.EqualFold(machine.State.Name, "stopped") {
		return errors.New("Docker import source must be recorded as stopped")
	}
	if err := checkPID(machine.PID, source.directory.Name()); err != nil {
		return fmt.Errorf("Docker import source appears active: %w", err)
	}
	pidFile, err := openatRegular(int(source.directory.Fd()), "pid")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect Docker import PID file: %w", err)
	}
	defer pidFile.Close()
	data, err := io.ReadAll(io.LimitReader(pidFile, 64))
	if err != nil || len(data) == 64 {
		return errors.New("Docker import source has an invalid PID file")
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 31)
	if err != nil || pid == 0 {
		return errors.New("Docker import source has an invalid PID file")
	}
	if err := checkPID(uint32(pid), "pid"); err != nil {
		return fmt.Errorf("Docker import source appears active: %w", err)
	}
	return nil
}

func dockerImportError(fallback codes.Code, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	return status.Error(fallback, err.Error())
}

func realDirectoryWithoutSymlinks(path string) (string, error) {
	for current := path; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return "", fmt.Errorf("inspect import source: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("Docker import source must not contain symlinks")
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", errors.New("Docker import source must be a directory")
	}
	return filepath.EvalSymlinks(path)
}

func pathsOverlap(first, second string) bool {
	for _, pair := range [][2]string{{first, second}, {second, first}} {
		relative, err := filepath.Rel(pair[0], pair[1])
		if err == nil && (relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))) {
			return true
		}
	}
	return false
}

func safeImportMachinesRoot(root, configured string) (string, error) {
	expected := filepath.Join(root, "machines")
	if configured == "" {
		configured = expected
	}
	if !filepath.IsAbs(configured) || filepath.Clean(configured) != expected {
		return "", errors.New("destination machines directory must be the canonical machines child of the state root")
	}
	info, err := os.Lstat(expected)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(expected, 0o700); err != nil {
			return "", err
		}
		return expected, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("destination machines directory must be a real directory")
	}
	resolved, err := filepath.EvalSymlinks(expected)
	if err != nil || resolved != expected {
		return "", errors.New("destination machines directory must be canonical")
	}
	return expected, nil
}

func validateImportRegularFile(path string, aligned bool) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() == 0 || aligned && info.Size()%512 != 0 {
		return fmt.Errorf("%s must be a nonempty regular file", path)
	}
	return nil
}

func digestFile(ctx context.Context, path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	buffer := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := file.Read(buffer)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func digestOpenFile(ctx context.Context, file *os.File) (string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	hash := sha256.New()
	buffer := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := file.Read(buffer)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
		}
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(hash.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

func digestBytes(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
