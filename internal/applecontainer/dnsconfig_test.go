package applecontainer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetDefaultDomain(t *testing.T) {
	const domain = "container.mach.local"
	for _, tc := range []struct {
		name, in, want string
		force, changed bool
		err            error
	}{
		{"absent file", "", "[dns]\ndomain = \"container.mach.local\"\n", false, true, nil},
		{"other keys", "# mine\n[build]\ncpus = 2\n", "# mine\n[build]\ncpus = 2\n\n[dns]\ndomain = \"container.mach.local\"\n", false, true, nil},
		{"no trailing newline", "[build]\ncpus = 2", "[build]\ncpus = 2\n\n[dns]\ndomain = \"container.mach.local\"\n", false, true, nil},
		{"empty dns table", "[build]\ncpus = 2\n\n[dns] # note\n\n[kernel]\nurl = \"x\"\n", "[build]\ncpus = 2\n\n[dns] # note\ndomain = \"container.mach.local\"\n\n[kernel]\nurl = \"x\"\n", false, true, nil},
		{"idempotent", "[dns]\ndomain = \"container.mach.local\" # ok\n", "[dns]\ndomain = \"container.mach.local\" # ok\n", false, false, nil},
		{"literal string", "[dns]\ndomain = 'container.mach.local'\n", "[dns]\ndomain = 'container.mach.local'\n", false, false, nil},
		{"foreign refused", "[dns]\ndomain = \"corp.example\"\n", "", false, false, ErrForeignDomain},
		{"foreign forced", "[dns]\n  domain = \"corp.example\" # old\n[x]\ndomain = \"keep\"\n", "[dns]\n  domain = \"container.mach.local\"\n[x]\ndomain = \"keep\"\n", true, true, nil},
		{"same key in another table", "[registry]\ndomain = \"docker.io\"\n", "[registry]\ndomain = \"docker.io\"\n\n[dns]\ndomain = \"container.mach.local\"\n", false, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, err := SetDefaultDomain([]byte(tc.in), domain, tc.force)
			if !errors.Is(err, tc.err) || changed != tc.changed || (tc.err == nil && string(got) != tc.want) {
				t.Fatalf("got %q changed=%t err=%v", got, changed, err)
			}
			if tc.err == nil {
				again, changed, err := SetDefaultDomain(got, domain, false)
				if err != nil || changed || string(again) != string(got) {
					t.Fatalf("second edit not a no-op: %q %t %v", again, changed, err)
				}
			}
		})
	}
	for _, in := range []string{"dns.domain = \"x\"\n", "dns = { domain = \"x\" }\n", "[dns]\ndomain = 5\n", "[dns]\ndomain = \"a\" b\n"} {
		if _, _, err := SetDefaultDomain([]byte(in), domain, true); err == nil {
			t.Errorf("accepted unsupported %q", in)
		}
	}
}

func TestClearDefaultDomain(t *testing.T) {
	const domain = "container.mach.local"
	got, changed, err := ClearDefaultDomain([]byte("[build]\ncpus = 2\n\n[dns]\n# keep\ndomain = \"container.mach.local\"\n"), domain, false)
	if err != nil || !changed || string(got) != "[build]\ncpus = 2\n\n[dns]\n# keep\n" {
		t.Fatalf("clear: %q %t %v", got, changed, err)
	}
	for _, in := range []string{"", "[dns]\n", "[build]\ndomain = \"container.mach.local\"\n"} {
		got, changed, err := ClearDefaultDomain([]byte(in), domain, false)
		if err != nil || changed || string(got) != in {
			t.Fatalf("no-op %q: %q %t %v", in, got, changed, err)
		}
	}
	foreign := []byte("[dns]\ndomain = \"corp.example\"\n")
	if _, _, err := ClearDefaultDomain(foreign, domain, false); !errors.Is(err, ErrForeignDomain) {
		t.Fatalf("foreign clear = %v", err)
	}
	if got, changed, err := ClearDefaultDomain(foreign, domain, true); err != nil || !changed || string(got) != "[dns]\n" {
		t.Fatalf("forced clear: %q %t %v", got, changed, err)
	}
}

func TestReadDefaultDomain(t *testing.T) {
	got, err := ReadDefaultDomain([]byte("[x]\ndomain = \"no\"\n[dns]\ndomain = \"yes\"\n"))
	if err != nil || got != "yes" {
		t.Fatalf("domain = %q, %v", got, err)
	}
}

func TestConfigureDNSEnableAndDisable(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".config", "container", "config.toml")
	var calls []string
	var states []string
	inspect := func(context.Context) (Snapshot, error) {
		return Snapshot{Compatible: true, State: states[0]}, nil
	}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] + " " + args[1] {
		case "system dns":
			return []byte(`[]`), nil
		case "system stop":
			states = []string{"stopped"}
		case "system start":
			states = []string{"running"}
		}
		return nil, nil
	}
	var sudo []string
	runner := func(_ context.Context, argv []string, _ []byte) error {
		sudo = append(sudo, strings.Join(argv, " "))
		return nil
	}
	wait := func(context.Context, time.Duration) error { return nil }

	states = []string{"running"}
	if err := configureDNS(t.Context(), true, false, path, "/bin/container", inspect, run, runner, wait, io.Discard); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "[dns]\ndomain = \"container.mach.local\"\n" {
		t.Fatalf("config = %q", data)
	}
	if len(sudo) != 1 || sudo[0] != "/usr/bin/sudo /bin/container system dns create container.mach.local" {
		t.Fatalf("sudo = %v", sudo)
	}
	if !strings.Contains(strings.Join(calls, "|"), "system stop") || !strings.Contains(strings.Join(calls, "|"), "system start") {
		t.Fatalf("running service not restarted: %v", calls)
	}

	// A stopped service stays stopped.
	calls, sudo, states = nil, nil, []string{"stopped"}
	if err := configureDNS(t.Context(), false, false, path, "/bin/container", inspect, run, runner, wait, io.Discard); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "[dns]\n" {
		t.Fatalf("config = %q", data)
	}
	if len(calls) != 0 || len(sudo) != 1 || !strings.HasSuffix(sudo[0], "system dns delete container.mach.local") {
		t.Fatalf("calls=%v sudo=%v", calls, sudo)
	}
}

func TestConfigureDNSPrintedCommandUpdatesConfigWithoutRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".config", "container", "config.toml")
	var calls []string
	inspect := func(context.Context) (Snapshot, error) {
		return Snapshot{Compatible: true, State: "running"}, nil
	}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "system" && args[1] == "dns" {
			return []byte(`[]`), nil
		}
		return nil, nil
	}
	runner := func(context.Context, []string, []byte) error { return ErrPrinted }
	var out strings.Builder

	if err := configureDNS(t.Context(), true, false, path, "/bin/container", inspect, run, runner, func(context.Context, time.Duration) error { return nil }, &out); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "[dns]\ndomain = \"container.mach.local\"\n" {
		t.Fatalf("config = %q, %v", data, err)
	}
	if strings.Contains(strings.Join(calls, "|"), "system stop") || strings.Contains(strings.Join(calls, "|"), "system start") {
		t.Fatalf("printed command restarted running service: %v", calls)
	}
	if got, want := out.String(), "Apple container DNS configuration updated for container.mach.local; run the printed command, then restart the service (/bin/container system stop && /bin/container system start)\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}
