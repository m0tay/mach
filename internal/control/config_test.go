package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestBootConcurrencyConfig(t *testing.T) {
	root := t.TempDir()
	s := &server{root: root}

	result, err := s.GetConfig(t.Context(), &api.GetConfigRequest{Key: "boot_concurrency"})
	if err != nil || len(result.GetEntries()) != 1 || result.GetEntries()[0].GetValue() != "3" {
		t.Fatalf("default boot concurrency: %v, %v", result, err)
	}

	for _, value := range []string{"0", "17", "-1", "3.5"} {
		t.Run("reject "+value, func(t *testing.T) {
			_, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "boot_concurrency", Value: value})
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("expected invalid argument, got %v", err)
			}
		})
	}

	if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "boot_concurrency", Value: "16"}); err != nil {
		t.Fatal(err)
	}
	result, err = s.GetConfig(t.Context(), &api.GetConfigRequest{Key: "boot_concurrency"})
	if err != nil || len(result.GetEntries()) != 1 || result.GetEntries()[0].GetValue() != "16" {
		t.Fatalf("updated boot concurrency: %v, %v", result, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil || !strings.Contains(string(data), "boot_concurrency: 16") {
		t.Fatalf("boot concurrency was not persisted: %s, %v", data, err)
	}
}

func TestSetConfigPreservesLegacyDiskKeyAndOtherSettings(t *testing.T) {
	for _, fixture := range []struct{ name, contents string }{
		{"config.yaml", "default_disk_gb: 25\nfuture_option: keep\n"},
		{"config.json", `{"default_disk_gb":25,"future_option":"keep"}`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, fixture.name)
			if err := os.WriteFile(path, []byte(fixture.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			s := &server{root: root}
			if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "default_disk_gib", Value: "30"}); err != nil {
				t.Fatal(err)
			}
			result, err := s.GetConfig(t.Context(), &api.GetConfigRequest{Key: "default_disk_gib"})
			if err != nil || len(result.GetEntries()) != 1 || result.GetEntries()[0].GetValue() != "30" {
				t.Fatalf("read updated setting: %v, %v", result, err)
			}
			option := &api.GetConfigRequest{Key: "rosetta"}
			inherited, err := s.GetConfig(t.Context(), option)
			if err != nil || len(inherited.GetEntries()) != 1 || inherited.GetEntries()[0].GetValue() != "true" {
				t.Fatalf("Rosetta default: %v, %v", inherited, err)
			}
			if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "rosetta", Value: "false"}); err != nil {
				t.Fatal(err)
			}
			state, err := s.load()
			if err != nil || state.Config.Rosetta {
				t.Fatalf("Rosetta remained enabled after config set: %+v, %v", state.Config, err)
			}
			data, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(data), "keep") || !strings.Contains(string(data), "default_disk_gb") ||
				strings.Contains(string(data), "default_disk_gib") {
				t.Fatalf("configuration did not retain the legacy key and unknown setting: %s, %v", data, err)
			}
		})
	}
}
