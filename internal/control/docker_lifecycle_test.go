package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/legacy"
	"go.yaml.in/yaml/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeDockerBackend struct {
	calls []string
	err   error
}

func (f *fakeDockerBackend) Start(context.Context, *api.Machine) error {
	f.calls = append(f.calls, "start")
	return f.err
}
func (f *fakeDockerBackend) Stop(context.Context, *api.Machine) error {
	f.calls = append(f.calls, "stop")
	return f.err
}
func (f *fakeDockerBackend) Restart(context.Context, *api.Machine) error {
	f.calls = append(f.calls, "restart")
	return f.err
}

func TestDockerLifecycleIsExplicitAndPreservesInfrastructure(t *testing.T) {
	root, descriptorPath, diskPath := writeDockerLifecycleFixture(t)
	descriptorBefore, _ := os.ReadFile(descriptorPath)
	diskBefore, _ := os.ReadFile(diskPath)
	backend := &fakeDockerBackend{}
	s := &server{root: root, dockerBackend: backend}

	if _, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "running"}); status.Code(err) != codes.Aborted {
		t.Fatalf("start before opt-in = %v", err)
	}
	enabled, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "enabled"})
	if err != nil || enabled.GetOperation().GetState() != "running" {
		t.Fatalf("enable = %v, %v", enabled, err)
	}
	if _, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "restarted"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "stopped"}); err != nil {
		t.Fatal(err)
	}
	disabled, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "disabled"})
	if err != nil || disabled.GetOperation().GetState() != "disabled" {
		t.Fatalf("disable = %v, %v", disabled, err)
	}
	if want := []string{"start", "restart", "stop", "stop"}; !reflect.DeepEqual(backend.calls, want) {
		t.Fatalf("backend calls = %v, want %v", backend.calls, want)
	}
	policy, present, err := readDockerPolicy(root)
	if err != nil || !present || policy.Enabled || policy.MachineID != "docker-id" {
		t.Fatalf("policy = %#v, %t, %v", policy, present, err)
	}
	descriptorAfter, _ := os.ReadFile(descriptorPath)
	diskAfter, _ := os.ReadFile(diskPath)
	if !reflect.DeepEqual(descriptorBefore, descriptorAfter) || !reflect.DeepEqual(diskBefore, diskAfter) {
		t.Fatal("Docker lifecycle mutated legacy infrastructure")
	}
}

func TestDockerEnableFailureRetainsDesiredPolicy(t *testing.T) {
	root, _, _ := writeDockerLifecycleFixture(t)
	sentinel := errors.New("runtime failed")
	s := &server{root: root, dockerBackend: &fakeDockerBackend{err: sentinel}}
	_, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "enabled"})
	if !errors.Is(err, sentinel) {
		t.Fatalf("enable error = %v", err)
	}
	policy, present, readErr := readDockerPolicy(root)
	if readErr != nil || !present || !policy.Enabled {
		t.Fatalf("desired policy = %#v, %t, %v", policy, present, readErr)
	}
}

func TestDockerDisableWithoutInfrastructureIsIdempotent(t *testing.T) {
	s := &server{root: t.TempDir(), dockerBackend: &fakeDockerBackend{}}
	response, err := s.SetEngineState(t.Context(), &api.SetEngineStateRequest{Name: "docker", DesiredState: "disabled"})
	if err != nil || response.GetOperation().GetState() != "disabled" {
		t.Fatalf("disable = %v, %v", response, err)
	}
}

func TestRunningProtectedMachineClientDoesNotUsePublicAutoStart(t *testing.T) {
	root, _, _ := writeDockerLifecycleFixture(t)
	s := &server{root: root, nativeWorkers: true}
	client, cleanup, err := s.runningMachineGuestClient(t.Context(), "docker-id")
	if client != nil || cleanup != nil || status.Code(err) != codes.Unavailable {
		t.Fatalf("protected client returned client=%t cleanup=%t error=%v", client != nil, cleanup != nil, err)
	}
}

func writeDockerLifecycleFixture(t *testing.T) (root, descriptorPath, diskPath string) {
	t.Helper()
	root = t.TempDir()
	descriptor := dockerMachine(t, root, "mach-system", "docker-id")
	descriptor.Config.CPUs = 2
	descriptor.Config.MemoryMiB = 2048
	descriptor.Config.DiskGiB = 1
	descriptor.State = legacy.RecordedState{Name: "stopped"}
	data, err := yaml.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptorPath = filepath.Join(descriptor.Directory, "machine.yaml")
	if err := os.WriteFile(descriptorPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	diskPath = filepath.Join(descriptor.Directory, "disk.raw")
	return root, descriptorPath, diskPath
}
