package portfwd

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sample = `[
 {"Names":["/web"],"Image":"registry:5000/x/NginX:alpine","Labels":{"com.docker.compose.service":"app","com.docker.compose.project":"shop"},
  "Ports":[{"PublicPort":8080,"Type":"tcp"},{"PublicPort":8080,"Type":"tcp"},{"PublicPort":9090},{"PublicPort":53,"Type":"udp"},{"PublicPort":0,"Type":"tcp"}]},
 {"Names":["/noports"],"Image":"redis","Ports":[{"Type":"tcp"}]},
 {"Names":["/k8s_x"],"Image":"a","Ports":[{"PublicPort":1}]},
 {"Names":["/pod"],"Image":"a","Labels":{"io.kubernetes.pod.name":"p"},"Ports":[{"PublicPort":2}]},
 {"Names":["/t"],"Image":"a","Labels":{"io.kubernetes.docker.type":"x"},"Ports":[{"PublicPort":3}]},
 {"Names":["/c"],"Image":"a","Labels":{"io.cri-containerd.kind":"x"},"Ports":[{"PublicPort":4}]},
 {"Names":["/p1"],"Image":"rancher/mirrored-pause:3","Ports":[{"PublicPort":5}]},
 {"Names":["/p2"],"Image":"foo/pause:1","Ports":[{"PublicPort":6}]},
 {"Names":[],"Image":"a","Ports":[{"PublicPort":7}]},
 {"Names":["/"],"Image":"a","Ports":[{"PublicPort":8}]},
 {"Names":["/db"],"Image":"postgres:16","Ports":[{"PublicPort":5432,"Type":"tcp"}]}
]`

func TestParseContainers(t *testing.T) {
	got, err := ParseContainers([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	want := []Route{
		{"web", "nginx", "app", "shop", []uint16{8080, 9090}},
		{"db", "postgres", "", "", []uint16{5432}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if _, err := ParseContainers([]byte("nope")); err == nil {
		t.Fatal("want error")
	}
}

func TestPublishedPorts(t *testing.T) {
	got := PublishedPorts([]Route{{Ports: []uint16{9090, 80}}, {Ports: []uint16{80, 22}}})
	if want := []uint16{22, 80, 9090}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestLookup(t *testing.T) {
	web := Route{"web", "nginx", "app", "shop", []uint16{8080, 9090}}
	db := Route{"db", "postgres", "", "", []uint16{5432}}
	both := []Route{web, db}
	tests := []struct {
		host   string
		routes []Route
		port   uint16
		ok     bool
	}{
		{"web.mach.local", both, 8080, true},
		{"WEB.Mach.Local.", both, 8080, true},
		{"web.mach.local:8080", both, 8080, true},
		{"db.mach.local:80", both, 5432, true},
		{"evil.com", []Route{db}, 0, false},
		{"localhost", []Route{db}, 0, false},
		{"web", both, 0, false},
		{".mach.local", []Route{db}, 0, false},
		{"app.shop.mach.local", both, 8080, true},
		{"shop-app.mach.local", both, 8080, true},
		{"postgres.mach.local", both, 5432, true},
		{"nginx.mach.local", both, 8080, true},
		{"[::1]:80", []Route{db}, 0, false},
		{"unknown.mach.local", both, 0, false},
		{"unknown.mach.local", []Route{db}, 5432, true},
		{"empty.mach.local", []Route{{Name: "empty"}}, 0, false},
		{"", []Route{db}, 0, false},
		{"web@9090.mach.local", both, 0, false},
		{"x", nil, 0, false},
	}
	for _, tc := range tests {
		port, ok := Lookup(tc.host, tc.routes)
		if port != tc.port || ok != tc.ok {
			t.Errorf("Lookup(%q) = %d,%v want %d,%v", tc.host, port, ok, tc.port, tc.ok)
		}
	}
}

func TestMatchUsesOnlyExactIdentities(t *testing.T) {
	routes := []Route{{Name: "web", ImageRepo: "nginx", ComposeService: "app", ComposeProject: "shop", Ports: []uint16{8080}}}
	tests := []struct {
		host string
		ok   bool
	}{
		{"web.mach.local", true},
		{"app.shop.mach.local", true},
		{"shop-app.mach.local", true},
		{"nginx.mach.local", true},
		{"WEB.MACH.LOCAL.", true},
		{"unknown.mach.local", false},
		{"nested.web.mach.local", false},
		{"extra.app.shop.mach.local", false},
		{"web.example", false},
	}
	for _, tc := range tests {
		_, ok := Match(tc.host, routes)
		if ok != tc.ok {
			t.Errorf("Match(%q) = %v want %v", tc.host, ok, tc.ok)
		}
	}
	if _, ok := Match("web.mach.local", []Route{{Name: "web"}}); ok {
		t.Fatal("route without published ports matched")
	}
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "pf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return sock
}

func TestFetchContainers(t *testing.T) {
	ctx := context.Background()
	sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(sample))
	})
	routes, err := FetchContainers(ctx, sock)
	if err != nil || len(routes) != 2 {
		t.Fatalf("routes=%v err=%v", routes, err)
	}

	bad := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) })
	if _, err := FetchContainers(ctx, bad); err == nil {
		t.Fatal("want status error")
	}

	big := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("[" + strings.Repeat(" ", maxBody) + "]"))
	})
	if _, err := FetchContainers(ctx, big); err == nil {
		t.Fatal("want size error")
	}

	if _, err := FetchContainers(ctx, filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("want dial error")
	}
}
