package dockerapi

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func unixServer(t *testing.T, handler http.Handler) (*httptest.Server, string) {
	t.Helper()
	path := filepath.Join(os.TempDir(), fmt.Sprintf("dockerapi-%d.sock", os.Getpid()))
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if errors.Is(err, syscall.EPERM) {
		t.Skipf("sandbox does not permit Unix sockets: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener = listener
	server.Start()
	t.Cleanup(func() { server.Close(); os.Remove(path) })
	return server, path
}

func TestVersionAndLists(t *testing.T) {
	pings := 0
	server, socket := unixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
			pings++
			w.Header().Set("API-Version", "1.43")
			w.WriteHeader(http.StatusOK)
		case "/v1.43/containers/json":
			fmt.Fprint(w, `[{"Id":"container-id","Names":["/web"],"Image":"nginx","State":"running","Status":"Up 2 minutes","Created":1700000000,"Ports":[{"IP":"127.0.0.1","PrivatePort":80,"PublicPort":8080,"Type":"tcp"},{"PrivatePort":443,"Type":"tcp"}]}]`)
		case "/v1.43/images/json":
			fmt.Fprint(w, `[{"Id":"sha256:0123456789abcdef","RepoTags":null,"Size":1234,"Created":1700000000,"Containers":2}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	_ = server
	c := New(socket)
	ctx := context.Background()
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	containers, err := c.Containers(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(containers) != 1 || containers[0].Name != "web" || containers[0].Ports != "127.0.0.1:8080->80/tcp, 443/tcp" {
		t.Fatalf("containers = %+v", containers)
	}
	images, err := c.Images(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || images[0].Repository != "<none>" || images[0].Tag != "<none>" || images[0].ID != "sha256:0123456789abcdef" {
		t.Fatalf("images = %+v", images)
	}
	if pings != 1 {
		t.Fatalf("ping count = %d", pings)
	}
}

func TestActions(t *testing.T) {
	var requests []string
	server, socket := unixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.41")
			return
		}
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		w.WriteHeader(http.StatusNoContent)
	}))
	_ = server
	c := New(socket)
	ctx := context.Background()
	for _, action := range []func(context.Context, string) error{c.Start, c.Stop, c.Restart} {
		if err := action(ctx, "abc"); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.RemoveContainer(ctx, "abc", true); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveImage(ctx, "sha256:abc", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /v1.41/containers/abc/start", "POST /v1.41/containers/abc/stop", "POST /v1.41/containers/abc/restart", "DELETE /v1.41/containers/abc?force=true", "DELETE /v1.41/images/sha256:abc?force=false"}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests = %v, want %v", requests, want)
	}
}

func TestLogs(t *testing.T) {
	server, socket := unixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.41")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/json") {
			fmt.Fprint(w, `{"Config":{"Tty":false}}`)
			return
		}
		frame := make([]byte, 8+5)
		frame[0] = 1
		binary.BigEndian.PutUint32(frame[4:8], 5)
		copy(frame[8:], "hello")
		w.Write(frame)
	}))
	_ = server
	logs, err := New(socket).Logs(context.Background(), "abc", 10)
	if err != nil || logs != "hello" {
		t.Fatalf("logs = %q, err = %v", logs, err)
	}

	server2, socket2 := unixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.41")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/json") {
			fmt.Fprint(w, `{"Config":{"Tty":true}}`)
			return
		}
		fmt.Fprint(w, "raw")
	}))
	_ = server2
	logs, err = New(socket2).Logs(context.Background(), "abc", 10)
	if err != nil || logs != "raw" {
		t.Fatalf("raw logs = %q, err = %v", logs, err)
	}
}

func TestErrorsAndUnreachable(t *testing.T) {
	server, socket := unixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.41")
			return
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"no such container"}`)
	}))
	_ = server
	err := New(socket).Start(context.Background(), "missing")
	if err == nil || !strings.Contains(err.Error(), "no such container") {
		t.Fatalf("error = %v", err)
	}
	missing := filepath.Join(os.TempDir(), fmt.Sprintf("dockerapi-missing-%d.sock", os.Getpid()))
	err = New(missing).Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "docker engine not reachable at "+missing) {
		t.Fatalf("unreachable error = %v", err)
	}
}
