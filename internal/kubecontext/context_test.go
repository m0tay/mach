package kubecontext

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

type call struct{ args []string }
type fakeRunner struct {
	responses []error
	calls     []call
	view      string
}

func (f *fakeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, call{append([]string(nil), args...)})
	if len(f.responses) == 0 {
		return nil, errors.New("unexpected command")
	}
	err := f.responses[0]
	f.responses = f.responses[1:]
	if len(args) == 4 && args[1] == "view" {
		return []byte(f.view), err
	}
	return nil, err
}
func sample() []byte {
	b := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	return []byte("clusters:\n- cluster:\n    certificate-authority-data: " + b("ca") + "\nusers:\n- user:\n    client-certificate-data: " + b("cert") + "\n    client-key-data: " + b("key") + "\n")
}
func TestBuild(t *testing.T) {
	got, err := Build(sample(), 26443)
	if err != nil {
		t.Fatal(err)
	}
	if got.Server != "https://127.0.0.1:26443" || string(got.CertificateAuthority) != "ca" || string(got.ClientCertificate) != "cert" || string(got.ClientKey) != "key" {
		t.Fatalf("spec = %#v", got)
	}
}

func TestYAMLIsStandaloneKubeconfig(t *testing.T) {
	spec, _ := Build(sample(), 26443)
	data, err := spec.YAML()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"current-context: mach", "name: mach", "server: https://127.0.0.1:26443", "certificate-authority-data: Y2E="} {
		if !strings.Contains(text, want) {
			t.Fatalf("kubeconfig omitted %q: %s", want, text)
		}
	}
}
func TestEnsureWritesThreeCommandsAndRemovesFiles(t *testing.T) {
	runner := &fakeRunner{responses: []error{nil, nil, nil, nil}, view: `{"contexts":[],"clusters":[]}`}
	spec, _ := Build(sample(), 26443)
	if err := Ensure(t.Context(), runner, spec); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"config", "view", "-o", "json"}, {"config", "set-cluster", "mach", "--server=https://127.0.0.1:26443"}, {"config", "set-credentials", "mach"}, {"config", "set-context", "mach", "--cluster=mach", "--user=mach"}}
	if len(runner.calls) != len(want) {
		t.Fatalf("calls = %#v", runner.calls)
	}
	for i := range want {
		if !reflect.DeepEqual(runner.calls[i].args[:len(want[i])], want[i]) {
			t.Fatalf("call %d = %#v", i, runner.calls[i].args)
		}
	}
	if got := runner.calls[1].args; len(got) != 6 || got[5] != "--embed-certs=true" {
		t.Fatalf("set-cluster = %#v", got)
	}
	if got := runner.calls[2].args; len(got) != 6 || got[5] != "--embed-certs=true" {
		t.Fatalf("set-credentials = %#v", got)
	}
	for _, command := range runner.calls[1:] {
		if strings.Contains(strings.Join(command.args, " "), "use-context") {
			t.Fatal("selected context")
		}
		for _, arg := range command.args {
			if strings.HasPrefix(arg, "--certificate-authority=") || strings.HasPrefix(arg, "--client-certificate=") || strings.HasPrefix(arg, "--client-key=") {
				if _, err := os.Stat(strings.SplitN(arg, "=", 2)[1]); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("temporary file remains: %s", arg)
				}
			}
		}
	}
}
func TestEnsurePreservesForeignContext(t *testing.T) {
	runner := &fakeRunner{responses: []error{nil}, view: `{"contexts":[{"name":"mach","context":{"cluster":"other"}}],"clusters":[{"name":"other","cluster":{"server":"https://elsewhere"}}]}`}
	spec, _ := Build(sample(), 26443)
	if err := Ensure(t.Context(), runner, spec); !errors.Is(err, ErrForeign) || len(runner.calls) != 1 {
		t.Fatalf("error = %v, calls = %#v", err, runner.calls)
	}
}
