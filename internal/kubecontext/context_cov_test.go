package kubecontext

import (
	"context"
	"errors"
	"testing"
)

func TestU9KubeContextBuildErrors(t *testing.T) {
	for _, input := range []struct {
		yaml []byte
		port uint16
	}{{nil, 1}, {[]byte("not: [yaml"), 1}, {[]byte("clusters: []\nusers: []"), 1}, {sample(), 0}} {
		if _, err := Build(input.yaml, input.port); err == nil {
			t.Fatalf("accepted yaml=%q port=%d", input.yaml, input.port)
		}
	}
	for _, broken := range []string{
		"clusters:\n- cluster: {}\nusers:\n- user: {}\n",
		"clusters:\n- cluster:\n    certificate-authority-data: !!!\nusers:\n- user:\n    client-certificate-data: YQ==\n    client-key-data: Yg==\n",
	} {
		if _, err := Build([]byte(broken), 1); err == nil {
			t.Fatalf("accepted broken config %q", broken)
		}
	}
}

func TestU9KubeContextEnsureInputAndCommandErrors(t *testing.T) {
	spec, _ := Build(sample(), 1)
	if err := Ensure(t.Context(), nil, spec); err == nil {
		t.Fatal("nil runner accepted")
	}
	for _, bad := range []Spec{{Server: "x"}, spec}[:1] {
		if err := Ensure(t.Context(), &fakeRunner{}, bad); err == nil {
			t.Fatal("incomplete spec accepted")
		}
	}
	runner := &fakeRunner{responses: []error{errors.New("view failed")}}
	if err := Ensure(t.Context(), runner, spec); err == nil {
		t.Fatal("view error lost")
	}
	runner = &fakeRunner{responses: []error{nil}, view: "not-json"}
	if err := Ensure(t.Context(), runner, spec); err == nil {
		t.Fatal("malformed view accepted")
	}
	runner = &fakeRunner{responses: []error{nil, errors.New("set failed")}, view: `{"contexts":[],"clusters":[]}`}
	if err := Ensure(context.Background(), runner, spec); err == nil {
		t.Fatal("set error lost")
	}
}
