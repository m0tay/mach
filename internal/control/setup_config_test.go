package control

import (
	"testing"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/codes"
)

func TestSetupConfigKeys(t *testing.T) {
	for _, test := range []struct {
		key, value string
		code       codes.Code
	}{
		{"default_distro", "debian", codes.OK}, {"default_distro", "nixos", codes.OK},
		{"default_distro", "plan9", codes.InvalidArgument}, {"default_distro", "", codes.InvalidArgument},
		{"share_users", "true", codes.OK}, {"share_users", "false", codes.OK}, {"share_users", "yes", codes.InvalidArgument},
	} {
		if _, err := parseConfigSetting(test.key, test.value); u5Code(err) != test.code {
			t.Errorf("%s=%q: %v, want %v", test.key, test.value, err, test.code)
		}
	}

	s := &server{root: t.TempDir()}
	get := func(key string) string {
		t.Helper()
		response, err := s.GetConfig(t.Context(), &api.GetConfigRequest{Key: key})
		if err != nil || len(response.GetEntries()) != 1 {
			t.Fatalf("get %s: %v, %v", key, response, err)
		}
		return response.GetEntries()[0].GetValue()
	}
	if get("default_distro") != "debian" || get("share_users") != "false" {
		t.Fatal("unset settings must read as Debian and not sharing")
	}
	for key, value := range map[string]string{"default_distro": "ubuntu", "share_users": "true"} {
		if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: key, Value: value}); err != nil {
			t.Fatal(err)
		}
		if got := get(key); got != value {
			t.Fatalf("%s = %q, want %q", key, got, value)
		}
	}
}

func TestCreateWithoutDistroUsesDefaultDistro(t *testing.T) {
	s, image := u5Server(t)
	// Name derives from the distro, so an unnamed create shows which one was used.
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Image: image}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetConfig(t.Context(), &api.SetConfigRequest{Key: "default_distro", Value: "fedora"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMachine(t.Context(), &api.CreateMachineRequest{Image: image}); err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListMachines(t.Context(), &api.ListMachinesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, machine := range listed.GetMachines() {
		names[machine.GetName()] = true
	}
	if !names["debian"] || !names["fedora"] {
		t.Fatalf("machines = %v, want debian (built-in default) and fedora (configured)", names)
	}
}
