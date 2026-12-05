package applecontainer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestInspectPinnedEngine(t *testing.T) {
	for _, tc := range []struct {
		name, version, status, want string
		compatible, clusters        bool
	}{
		{"running", "1.7.1", "running", "running", true, true},
		{"stopped", "1.7.1", "not running", "stopped", true, false},
		{"unregistered", "1.7.1", "unregistered", "stopped", true, false},
		{"newer compatible", "1.8.0", "running", "running", true, true},
		{"older release", "1.7.0", "", "unverified version", false, false},
		{"new major", "2.0.0", "", "unverified version", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls [][]string
			snapshot, err := inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
				calls = append(calls, args)
				switch {
				case slices.Equal(args, []string{"system", "version", "--format", "json"}):
					return []byte(`[{"appName":"container","version":"` + tc.version + `"}]`), nil
				case slices.Equal(args, []string{"system", "status", "--format", "json"}):
					data := []byte(`{"status":"` + tc.status + `"}`)
					if tc.status != "running" {
						return data, errors.New("exit status 1")
					}
					return data, nil
				case tc.clusters && slices.Equal(args, []string{"cluster", "list", "--format", "json"}):
					return []byte(`[{"id":"prod","status":{"state":"running","nodes":[]}},{"id":"dev","status":{"state":"degraded","nodes":[]}}]`), nil
				case tc.clusters && slices.Equal(args, []string{"system", "dns", "list", "--format", "json"}):
					return []byte(`["internal.example","container.mach.local"]`), nil
				case tc.clusters && slices.Equal(args, []string{"system", "property", "list", "--format", "json"}):
					return []byte(`{"build":{"cpus":2},"dns":{"domain":"container.mach.local"}}`), nil
				default:
					t.Fatalf("unexpected engine command: %v", args)
					return nil, nil
				}
			}, true)
			if err != nil || snapshot.State != tc.want || snapshot.Compatible != tc.compatible {
				t.Fatalf("engine snapshot: %+v, %v", snapshot, err)
			}
			if tc.clusters && (len(snapshot.Clusters) != 2 || snapshot.Clusters[0].ID != "dev" || snapshot.Clusters[0].Status.State != "degraded") {
				t.Fatalf("cluster snapshot: %+v", snapshot.Clusters)
			}
			if tc.clusters && (!slices.Equal(snapshot.DNSDomains, []string{"container.mach.local", "internal.example"}) || snapshot.Diagnostic != "") {
				t.Fatalf("DNS snapshot: %+v", snapshot)
			}
			if !snapshot.Compatible && len(calls) != 1 {
				t.Fatalf("unsupported runtime executed commands after version check: %v", calls)
			}
		})
	}
}

func TestInspectReportsMissingDNSDomainWithoutConfiguringIt(t *testing.T) {
	var calls [][]string
	snapshot, err := inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, slices.Clone(args))
		switch {
		case slices.Equal(args, []string{"system", "version", "--format", "json"}):
			return []byte(`[{"appName":"container","version":"1.7.1"}]`), nil
		case slices.Equal(args, []string{"system", "status", "--format", "json"}):
			return []byte(`{"status":"running"}`), nil
		case slices.Equal(args, []string{"cluster", "list", "--format", "json"}):
			return []byte(`[]`), nil
		case slices.Equal(args, []string{"system", "dns", "list", "--format", "json"}):
			return []byte(`["internal.example"]`), nil
		default:
			t.Fatalf("unexpected engine command: %v", args)
			return nil, nil
		}
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Diagnostic != "Apple container DNS domain container.mach.local is not configured; run machctl container dns enable" {
		t.Fatalf("diagnostic = %q", snapshot.Diagnostic)
	}
	for _, call := range calls {
		if slices.Contains(call, "create") || slices.Contains(call, "delete") {
			t.Fatalf("inspection mutated DNS configuration: %v", call)
		}
	}
}

func TestCompatibleVersionPolicy(t *testing.T) {
	for _, test := range []struct {
		actual string
		want   bool
		err    bool
	}{
		{"1.7.1", true, false},
		{"v1.7.2", true, false},
		{"1.8.0", true, false},
		{"1.7.0", false, false},
		{"2.0.0", false, false},
		{"1.07.1", false, true},
		{"development", false, true},
	} {
		got, err := compatibleVersion(test.actual, "1.7.1")
		if got != test.want || (err != nil) != test.err {
			t.Errorf("version %q = %t, %v", test.actual, got, err)
		}
	}
}

func TestFindExecutableFallsBackToPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "container")
	if err := os.WriteFile(path, []byte("fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	stat := func(candidate string) (os.FileInfo, error) {
		if candidate == path {
			return os.Stat(candidate)
		}
		return nil, os.ErrNotExist
	}
	got, err := findExecutable(func(string) string { return "/fixture/bin" }, stat, func(string) (string, error) { return path, nil })
	if err != nil || got != path {
		t.Fatalf("executable = %q, %v", got, err)
	}
	if _, err := findExecutable(func(string) string { return "" }, stat, func(string) (string, error) {
		t.Fatal("empty PATH should not be searched")
		return "", nil
	}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing executable = %v", err)
	}
}

func TestSetRunningWaitsForRequestedState(t *testing.T) {
	for _, wantRunning := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop", true: "start"}[wantRunning], func(t *testing.T) {
			inspections := 0
			inspect := func(context.Context) (Snapshot, error) {
				inspections++
				if inspections == 1 {
					return Snapshot{Compatible: true, State: map[bool]string{false: "running", true: "stopped"}[wantRunning]}, nil
				}
				return Snapshot{Compatible: true, State: map[bool]string{false: "stopped", true: "running"}[wantRunning]}, nil
			}
			var command []string
			run := func(_ context.Context, args ...string) ([]byte, error) {
				command = slices.Clone(args)
				return nil, nil
			}
			wait := func(context.Context, time.Duration) error { return nil }
			snapshot, err := setRunning(t.Context(), wantRunning, inspect, run, wait)
			if err != nil || snapshot.State != map[bool]string{false: "stopped", true: "running"}[wantRunning] ||
				len(command) < 2 || command[0] != "system" || command[1] != map[bool]string{false: "stop", true: "start"}[wantRunning] {
				t.Fatalf("snapshot=%+v command=%v err=%v", snapshot, command, err)
			}
		})
	}
}

func TestInspectDiagnosesDomainThatIsNotTheDefault(t *testing.T) {
	for _, tc := range []struct{ properties, want string }{
		{`{"dns":{}}`, "Apple container DNS domain container.mach.local exists but is not the default domain, so container names do not resolve on the host; run machctl container dns enable"},
		{`{"dns":{"domain":"corp.example"}}`, "Apple container DNS domain container.mach.local exists but the default domain is corp.example, so container names do not resolve on the host; run machctl container dns enable --force"},
		{`{"dns":{"domain":"container.mach.local"}}`, ""},
	} {
		snapshot, err := inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
			switch {
			case slices.Equal(args, []string{"system", "version", "--format", "json"}):
				return []byte(`[{"appName":"container","version":"1.7.1"}]`), nil
			case slices.Equal(args, []string{"system", "status", "--format", "json"}):
				return []byte(`{"status":"running"}`), nil
			case slices.Equal(args, []string{"cluster", "list", "--format", "json"}):
				return []byte(`[]`), nil
			case slices.Equal(args, []string{"system", "dns", "list", "--format", "json"}):
				return []byte(`["container.mach.local"]`), nil
			case slices.Equal(args, []string{"system", "property", "list", "--format", "json"}):
				return []byte(tc.properties), nil
			}
			t.Fatalf("unexpected engine command: %v", args)
			return nil, nil
		}, true)
		if err != nil || snapshot.Diagnostic != tc.want {
			t.Fatalf("properties %s: diagnostic %q, %v", tc.properties, snapshot.Diagnostic, err)
		}
	}
}
