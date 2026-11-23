package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/sshclient"
)

type bootstrapCall struct {
	kind  string
	trust sshclient.TrustMode
	path  string
	data  []byte
	mode  os.FileMode
}

type fakeBootstrapSSH struct {
	calls  []bootstrapCall
	failAt int
}

func (fake *fakeBootstrapSSH) record(call bootstrapCall) error {
	fake.calls = append(fake.calls, call)
	if fake.failAt != 0 && len(fake.calls) == fake.failAt {
		return errors.New("injected failure")
	}
	return nil
}

func (fake *fakeBootstrapSSH) WriteFile(_ context.Context, trust sshclient.TrustMode, path string, data []byte, mode os.FileMode) error {
	return fake.record(bootstrapCall{kind: "write", trust: trust, path: path, data: data, mode: mode})
}

func (fake *fakeBootstrapSSH) RunScript(_ context.Context, trust sshclient.TrustMode, data []byte) ([]byte, error) {
	err := fake.record(bootstrapCall{kind: "script", trust: trust, data: data})
	return nil, err
}

func TestInstallLegacyAgentStagesBeforeStarting(t *testing.T) {
	fake := &fakeBootstrapSSH{}
	id := "00112233-4455-4677-8899-aabbccddeeff"
	if err := installLegacyAgent(t.Context(), fake, id, []byte("agent"), guestIdentity{"alice", 501, 20}, sshclient.TrustNew); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 4 {
		t.Fatalf("calls = %+v", fake.calls)
	}
	if fake.calls[0].kind != "script" || fake.calls[0].trust != sshclient.TrustNew ||
		fake.calls[1].path != "/usr/local/bin/mach-agent" || fake.calls[1].mode != 0o755 ||
		fake.calls[2].path != "/etc/systemd/system/mach-agent.service" || fake.calls[2].mode != 0o644 ||
		fake.calls[3].kind != "script" || !strings.Contains(string(fake.calls[3].data), "systemctl is-active") {
		t.Fatalf("unsafe bootstrap order: %+v", fake.calls)
	}
	unit := string(fake.calls[2].data)
	if !strings.Contains(unit, "--machine-id "+id+" --user alice") || !strings.Contains(unit, "Conflicts=shutdown.target") {
		t.Fatalf("unit = %s", unit)
	}
}

func TestInstallLegacyAgentStopsAtEveryFailedStage(t *testing.T) {
	for stage := 1; stage <= 4; stage++ {
		fake := &fakeBootstrapSSH{failAt: stage}
		err := installLegacyAgent(t.Context(), fake, "00112233-4455-4677-8899-aabbccddeeff", []byte("agent"), guestIdentity{"alice", 501, 20}, sshclient.TrustNew)
		if err == nil || len(fake.calls) != stage {
			t.Fatalf("stage %d: calls=%d err=%v", stage, len(fake.calls), err)
		}
	}
}

func TestBootstrapLegacyAgentBlocksRollbackBeforeMutation(t *testing.T) {
	id := "00112233-4455-4677-8899-aabbccddeeff"
	identity := guestIdentity{"alice", 501, 20}

	t.Run("guard failure", func(t *testing.T) {
		fake := &fakeBootstrapSSH{}
		missingRoot := filepath.Join(t.TempDir(), "missing")
		err := bootstrapLegacyAgent(t.Context(), missingRoot, fake, id, []byte("agent"), identity)
		if err == nil || len(fake.calls) != 1 || fake.calls[0].kind != "script" ||
			fake.calls[0].trust != sshclient.TrustNew || string(fake.calls[0].data) != "true\n" {
			t.Fatalf("guard failure mutated guest: calls=%+v err=%v", fake.calls, err)
		}
	})

	t.Run("pinned mutation", func(t *testing.T) {
		fake := &fakeBootstrapSSH{}
		root := t.TempDir()
		if err := bootstrapLegacyAgent(t.Context(), root, fake, id, []byte("agent"), identity); err != nil {
			t.Fatal(err)
		}
		guard, err := os.ReadFile(filepath.Join(root, "migration-rollback-blocked"))
		if err != nil || string(guard) != "Legacy guest agent bootstrap\n" {
			t.Fatalf("rollback guard = %q, %v", guard, err)
		}
		if len(fake.calls) != 5 || fake.calls[0].trust != sshclient.TrustNew {
			t.Fatalf("bootstrap calls = %+v", fake.calls)
		}
		for _, call := range fake.calls[1:] {
			if call.trust != sshclient.TrustPinned {
				t.Fatalf("mutation did not use pinned host key: %+v", call)
			}
		}
	})
}

func TestLegacyBootstrapUnitRejectsUnsafeIdentity(t *testing.T) {
	for _, test := range [][2]string{{"fixture", "alice"}, {"00112233-4455-4677-8899-aabbccddeeff", "root"}, {"00112233-4455-4677-8899-aabbccddeeff", "a b"}} {
		if _, err := legacyBootstrapUnit(test[0], test[1]); err == nil {
			t.Fatalf("accepted identity %q %q", test[0], test[1])
		}
	}
}

func TestWorkerReadyAttestsOnlyLegacyAgent(t *testing.T) {
	for _, managed := range []bool{false, true} {
		name := "legacy"
		if managed {
			name = "managed"
		}
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			id := "00112233-4455-4677-8899-aabbccddeeff"
			if managed {
				if err := os.WriteFile(filepath.Join(directory, managedDiskMarker), []byte(id), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			worker := &managedWorker{directory: directory}
			s := &server{}
			s.workers.byID = map[string]*managedWorker{id: worker}
			s.workerReady(id, "fixture", worker, "192.0.2.10")
			if !worker.ready {
				t.Fatal("worker was not marked ready")
			}
			data, err := os.ReadFile(filepath.Join(directory, legacyAgentMarker))
			if managed && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("managed disk received legacy marker: %q, %v", data, err)
			}
			if !managed && (err != nil || string(data) != id) {
				t.Fatalf("legacy attestation: %q, %v", data, err)
			}
		})
	}
}

func TestManagedDiskMarkerMustBeRegularAndExact(t *testing.T) {
	directory := t.TempDir()
	id := "00112233-4455-4677-8899-aabbccddeeff"
	marker := filepath.Join(directory, managedDiskMarker)
	if managed, err := isManagedDisk(directory, id); err != nil || managed {
		t.Fatalf("missing marker = %t, %v", managed, err)
	}
	if err := os.WriteFile(filepath.Join(directory, "target"), []byte(id), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", marker); err != nil {
		t.Fatal(err)
	}
	if _, err := isManagedDisk(directory, id); err == nil {
		t.Fatal("accepted symlinked managed marker")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := isManagedDisk(directory, id); err == nil {
		t.Fatal("accepted mismatched managed marker")
	}
	if err := os.WriteFile(marker, []byte(id), 0o600); err != nil {
		t.Fatal(err)
	}
	if managed, err := isManagedDisk(directory, id); err != nil || !managed {
		t.Fatalf("exact marker = %t, %v", managed, err)
	}
}
