package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	guest "github.com/m0tay/mach/internal/gen/mach/guest/v1alpha1"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var templateName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

var ephemeralClientOnceCall = func(s *server, ctx context.Context, distro string) (guest.GuestServiceClient, func() error, error) {
	return s.ephemeralClientOnce(ctx, distro)
}

type ephemeralTemplate struct {
	MachineID string `json:"machine_id"`
	CPUs      uint32 `json:"cpus"`
	MemoryMiB uint64 `json:"memory_mib"`
}

func loadEphemeralTemplate(root, distro string) (ephemeralTemplate, string, error) {
	if !templateName.MatchString(distro) {
		return ephemeralTemplate{}, "", status.Error(codes.InvalidArgument, "invalid distro identifier")
	}
	dir := filepath.Join(root, "templates", distro)
	resolved, err := filepath.EvalSymlinks(dir)
	if errors.Is(err, os.ErrNotExist) {
		return ephemeralTemplate{}, "", status.Error(codes.NotFound, "no prepared template for this distro")
	}
	if err != nil || resolved != dir {
		return ephemeralTemplate{}, "", status.Error(codes.FailedPrecondition, "template directory must be inside the controller state directory without symlinks")
	}
	data, _, err := readRegular(filepath.Join(dir, "template.json"))
	if err != nil {
		return ephemeralTemplate{}, "", status.Error(codes.FailedPrecondition, err.Error())
	}
	var template ephemeralTemplate
	if err := json.Unmarshal(data, &template); err != nil || strings.TrimSpace(template.MachineID) == "" ||
		template.CPUs == 0 || template.MemoryMiB == 0 {
		return ephemeralTemplate{}, "", status.Error(codes.FailedPrecondition, "template must define machine_id, cpus, and memory_mib")
	}
	return template, filepath.Join(dir, "disk.raw"), nil
}

func (s *server) ephemeralClient(ctx context.Context, distro string) (guest.GuestServiceClient, func() error, error) {
	for attempt := 0; ; attempt++ {
		client, finish, err := ephemeralClientOnceCall(s, ctx, distro)
		if err == nil {
			return client, finish, nil
		}
		if attempt == 0 && errors.Is(err, errAgentStartupTimeout) && ctx.Err() == nil {
			s.events.publish("worker.retry", distro, "retrying after guest agent startup timeout", timestamppb.Now())
			continue
		}
		return nil, nil, err
	}
}

func (s *server) ephemeralClientOnce(ctx context.Context, distro string) (guest.GuestServiceClient, func() error, error) {
	if strings.EqualFold(distro, "nixos") {
		return nil, nil, status.Error(codes.FailedPrecondition, "nixos is not available for one-off guests; create one with: machctl vm create nixos")
	}
	if !s.nativeWorkers {
		return nil, nil, status.Error(codes.Unavailable, "ephemeral VMs require Apple Silicon macOS")
	}
	select {
	case s.ephemeral <- struct{}{}:
	default:
		return nil, nil, status.Error(codes.ResourceExhausted, "ephemeral worker limit reached")
	}
	s.workers.mu.Lock()
	if s.workers.closing || ctx.Err() != nil {
		s.workers.mu.Unlock()
		<-s.ephemeral
		return nil, nil, status.Error(codes.Unavailable, "controller is shutting down or request expired")
	}
	s.ephemeralDone.Add(1)
	s.workers.mu.Unlock()

	var cleanup []func() error
	finish := func() error {
		defer s.ephemeralDone.Done()
		defer func() { <-s.ephemeral }()
		var err error
		for i := len(cleanup) - 1; i >= 0; i-- {
			err = errors.Join(err, cleanup[i]())
		}
		return err
	}
	ready := false
	defer func() {
		if !ready {
			finish()
		}
	}()
	template, disk, err := loadEphemeralTemplate(s.root, distro)
	_, catalogued := cloudImages[distro]
	if err != nil && (status.Code(err) != codes.NotFound || !catalogued) {
		return nil, nil, err
	}
	acquireImage := err != nil
	scratch, err := os.MkdirTemp(filepath.Join(s.root, "run"), "ephemeral-")
	if err != nil {
		return nil, nil, status.Error(codes.Internal, err.Error())
	}
	lease, err := openEphemeralLease(scratch, true)
	if err != nil {
		return nil, nil, status.Error(codes.Internal, errors.Join(err, os.RemoveAll(scratch)).Error())
	}
	cleanup = append(cleanup, lease.Close, func() error { return os.RemoveAll(scratch) })
	id := filepath.Base(scratch)
	var seedPath string
	state, err := s.load()
	if err != nil {
		return nil, nil, err
	}
	rosetta := state.Config.Rosetta
	if acquireImage {
		template, disk, err = prepareCloudTemplate(ctx, s.root, scratch, distro, id)
		if err != nil {
			return nil, nil, err
		}
		seedPath = filepath.Join(scratch, "cidata.iso")
	}
	socket := GuestSocketPath(s.root, id)
	cleanup = append(cleanup, func() error {
		info, err := os.Lstat(socket)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("ephemeral worker socket path contains a different file type")
		}
		return os.Remove(socket)
	})
	log, err := os.CreateTemp(filepath.Join(s.root, "run"), "ephemeral-*.log")
	if err != nil {
		return nil, nil, status.Error(codes.Internal, err.Error())
	}
	defer log.Close()
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, status.Error(codes.Internal, err.Error())
	}
	args := []string{"worker-ephemeral-serve", disk,
		strconv.FormatUint(uint64(template.CPUs), 10), strconv.FormatUint(template.MemoryMiB, 10),
		scratch, template.MachineID, id}
	if seedPath != "" {
		args = append(args, seedPath)
		if !rosetta {
			args = append(args, "--no-rosetta")
		}
	}
	cmd := exec.Command(executable, args...)
	// The worker inherits the lease so recovery cannot delete a disk
	// while an orphaned worker is still using it.
	cmd.ExtraFiles = []*os.File{lease}
	cmd.Args[0] = "machd"
	cmd.Env = environmentWith("MACH_HOME", s.root)
	cmd.Stdout, cmd.Stderr = log, log
	closeWatchdog, err := attachParentWatchdog(cmd)
	if err != nil {
		return nil, nil, status.Error(codes.Internal, err.Error())
	}
	cleanup = append(cleanup, closeWatchdog)
	if err := ctx.Err(); err != nil {
		return nil, nil, status.FromContextError(err).Err()
	}
	bootRelease, _, err := s.bootGateFor(state.Config).acquire(ctx, func(position int) {
		s.events.publish("worker.queued", distro, fmt.Sprintf("waiting for boot slot (position %d)", position), timestamppb.Now())
	})
	if err != nil {
		if errors.Is(err, errBootGateClosed) {
			return nil, nil, status.Error(codes.Unavailable, "controller is shutting down")
		}
		return nil, nil, status.FromContextError(err).Err()
	}
	if err := cmd.Start(); err != nil {
		bootRelease()
		return nil, nil, status.Error(codes.Unavailable, err.Error())
	}
	w := &managedWorker{process: cmd.Process, done: make(chan struct{}), readyDone: make(chan struct{}), bootRelease: bootRelease, logPath: log.Name()}
	go func() {
		err := cmd.Wait()
		if cmd.ProcessState != nil {
			w.exitCode = cmd.ProcessState.ExitCode()
			w.agentStartupTimedOut = w.exitCode == agentStartupTimeoutExitCode
		}
		close(w.done)
		w.releaseBootSlot()
		_ = err
	}()
	cleanup = append(cleanup, func() error {
		select {
		case <-w.done:
			return nil
		default:
		}
		err := cmd.Process.Signal(syscall.SIGTERM)
		if errors.Is(err, os.ErrProcessDone) {
			err = nil
		}
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-w.done:
			return err
		case <-timer.C:
			killErr := cmd.Process.Kill()
			<-w.done
			if errors.Is(killErr, os.ErrProcessDone) {
				killErr = nil
			}
			return errors.Join(err, killErr, errors.New("ephemeral worker required forced process termination"))
		}
	})
	connection, err := connectSocket(socket)
	if err != nil {
		return nil, nil, status.Error(codes.Unavailable, err.Error())
	}
	cleanup = append(cleanup, connection.Close)
	client := guest.NewGuestServiceClient(connection)
	if err := s.waitForWorker(ctx, client, w, &api.Machine{Id: template.MachineID, Name: distro}); err != nil {
		return nil, nil, err
	}
	ready = true
	return client, finish, nil
}

func prepareCloudTemplate(ctx context.Context, root, scratch, distro, id string) (ephemeralTemplate, string, error) {
	agent, err := bundledGuestAgent()
	if err != nil {
		return ephemeralTemplate{}, "", status.Error(codes.FailedPrecondition, err.Error())
	}
	prepare, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	disk, err := ensurePreparedImage(prepare, root, distro)
	if err == nil {
		err = createAgentSeed(prepare, scratch, id, id, agent, false, "")
	}
	if err != nil {
		if prepare.Err() != nil {
			return ephemeralTemplate{}, "", status.FromContextError(prepare.Err()).Err()
		}
		return ephemeralTemplate{}, "", status.Errorf(codes.FailedPrecondition, "prepare ephemeral image: %v", err)
	}
	return ephemeralTemplate{MachineID: id, CPUs: 2, MemoryMiB: 2048}, disk, nil
}

const ephemeralLeaseName = ".worker-lease"

func openEphemeralLease(directory string, create bool) (*os.File, error) {
	flags := 0
	if create {
		flags = unix.O_CREAT | unix.O_EXCL
	}
	return openWorkerLease(filepath.Join(directory, ephemeralLeaseName), flags)
}

func recoverEphemeralScratch(root string) error {
	entries, err := os.ReadDir(filepath.Join(root, "run"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsDir() || !strings.HasPrefix(entry.Name(), "ephemeral-") {
			continue
		}
		path := filepath.Join(root, "run", entry.Name())
		lease, err := openEphemeralLease(path, false)
		switch {
		case errors.Is(err, unix.EWOULDBLOCK):
			continue
		case errors.Is(err, os.ErrNotExist):
			// Pre-lease versions only permit recovery of empty scratch.
			err = os.Remove(path)
			if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, os.ErrNotExist) {
				continue
			}
		case err == nil:
			err = removeStaleSocket(GuestSocketPath(root, entry.Name()))
			if err == nil {
				err = os.RemoveAll(path)
			}
			err = errors.Join(err, lease.Close())
		}
		if err != nil {
			return fmt.Errorf("recover ephemeral scratch %s: %w", path, err)
		}
	}
	return nil
}
