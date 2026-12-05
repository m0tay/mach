package machdns

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const testAddr = "127.0.0.1:5354"

func TestResolverContent(t *testing.T) {
	got, err := ResolverContent(testAddr)
	if err != nil || string(got) != "nameserver 127.0.0.1\nport 5354\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, bad := range []string{"", "127.0.0.1", "8.8.8.8:53", "[::1]:5354", "localhost:5354", "127.0.0.1:0", "127.0.0.1:x"} {
		if _, err := ResolverContent(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestReadResolver(t *testing.T) {
	dir := t.TempDir()
	if s, err := ReadResolver(filepath.Join(dir, "missing"), testAddr); err != nil || s != ResolverAbsent {
		t.Fatalf("missing: %v, %v", s, err)
	}
	cases := []struct {
		name, body string
		want       ResolverState
	}{
		{"legacy", "nameserver 127.0.0.1\nport 5354\n", ResolverConfigured},
		{"comments and blanks", "# mach\n\nnameserver 127.0.0.1\n\n  port   5354  \n", ResolverConfigured},
		{"no trailing newline", "nameserver 127.0.0.1\nport 5354", ResolverConfigured},
		{"other port", "nameserver 127.0.0.1\nport 5355\n", ResolverStale},
		{"other loopback", "nameserver 127.0.0.2\nport 5354\n", ResolverStale},
		{"other nameserver", "nameserver 8.8.8.8\nport 5354\n", ResolverForeign},
		{"two nameservers", "nameserver 127.0.0.1\nnameserver 1.1.1.1\nport 5354\n", ResolverForeign},
		{"option", "nameserver 127.0.0.1\nport 5354\nsearch example.com\n", ResolverForeign},
		{"timeout option", "nameserver 127.0.0.1\nport 5354\ntimeout 1\n", ResolverForeign},
		{"missing port", "nameserver 127.0.0.1\n", ResolverForeign},
		{"empty", "", ResolverForeign},
		{"ipv6", "nameserver ::1\nport 5354\n", ResolverForeign},
	}
	for _, c := range cases {
		p := filepath.Join(dir, "f")
		if err := os.WriteFile(p, []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if s, err := ReadResolver(p, testAddr); err != nil || s != c.want {
			t.Errorf("%s: got %v, %v; want %v", c.name, s, err, c.want)
		}
	}
}

// localRunner performs the sudo argv locally, minus the sudo prefix.
func localRunner(t *testing.T, calls *[][]string) Runner {
	return func(_ context.Context, argv []string, stdin []byte) error {
		*calls = append(*calls, argv)
		if argv[0] != "/usr/bin/sudo" {
			t.Fatalf("argv not sudo: %v", argv)
		}
		switch argv[1] {
		case "/bin/mkdir":
			return os.MkdirAll(argv[3], 0o755)
		case "/usr/bin/tee":
			return os.WriteFile(argv[2], stdin, 0o644)
		case "/bin/rm":
			return os.Remove(argv[3])
		}
		t.Fatalf("unexpected argv %v", argv)
		return nil
	}
}

func TestInstallRemoveResolver(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "resolver", "mach.local")
	var calls [][]string
	run := localRunner(t, &calls)

	if err := RemoveResolver(ctx, path, run); err != nil || len(calls) != 0 {
		t.Fatalf("remove absent: %v, calls %v", err, calls)
	}
	if err := InstallResolver(ctx, path, testAddr, run); err != nil {
		t.Fatal(err)
	}
	if s, _ := ReadResolver(path, testAddr); s != ResolverConfigured {
		t.Fatalf("state %v", s)
	}
	n := len(calls)
	if err := InstallResolver(ctx, path, testAddr, run); err != nil || len(calls) != n {
		t.Fatalf("reinstall should be a no-op: %v", err)
	}
	// Stale is rewritten.
	if err := InstallResolver(ctx, path, "127.0.0.1:6000", run); err != nil {
		t.Fatal(err)
	}
	if s, _ := ReadResolver(path, "127.0.0.1:6000"); s != ResolverConfigured {
		t.Fatalf("stale not rewritten: %v", s)
	}
	if err := RemoveResolver(ctx, path, run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file remains: %v", err)
	}
}

func TestResolverRefusesForeign(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "mach.local")
	if err := os.WriteFile(path, []byte("nameserver 10.0.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	run := localRunner(t, &calls)
	if err := InstallResolver(ctx, path, testAddr, run); err == nil {
		t.Error("install should refuse foreign")
	}
	if err := RemoveResolver(ctx, path, run); err == nil {
		t.Error("remove should refuse foreign")
	}
	if len(calls) != 0 {
		t.Errorf("runner called: %v", calls)
	}
}

func TestInstallResolverRunnerError(t *testing.T) {
	boom := errors.New("boom")
	path := filepath.Join(t.TempDir(), "mach.local")
	err := InstallResolver(context.Background(), path, testAddr, func(context.Context, []string, []byte) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}
