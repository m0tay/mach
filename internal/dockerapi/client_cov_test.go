package dockerapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type u9RoundTripper func(*http.Request) (*http.Response, error)

func (f u9RoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func u9Response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func u9Client(handler u9RoundTripper) *Client {
	return &Client{socket: "fixture.sock", http: &http.Client{Transport: handler}}
}

func TestU9DockerAPICompleteActionsAndLogs(t *testing.T) {
	var calls []string
	c := u9Client(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		switch r.URL.Path {
		case "/_ping":
			resp := u9Response(200, "OK")
			resp.Header.Set("API-Version", "1.43")
			return resp, nil
		case "/v1.43/containers/json":
			return u9Response(200, `[{"Id":"c","Names":["/web"],"Image":"nginx","State":"running","Status":"Up","Created":10,"Ports":[{"IP":"127.0.0.1","PrivatePort":80,"PublicPort":8080,"Type":"tcp"}]}]`), nil
		case "/v1.43/images/json":
			return u9Response(200, `[{"Id":"i","RepoTags":["registry/x:latest","untagged"],"Size":2,"Created":10,"Containers":1}]`), nil
		case "/v1.43/containers/c/json":
			return u9Response(200, `{"Config":{"Tty":false}}`), nil
		case "/v1.43/containers/c/logs":
			body := []byte("hello")
			frame := make([]byte, 8+len(body))
			frame[3] = 1
			frame[7] = byte(len(body))
			copy(frame[8:], body)
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(frame)))}, nil
		default:
			return u9Response(204, ""), nil
		}
	})
	if err := c.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := c.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	containers, err := c.Containers(t.Context(), false)
	if err != nil || len(containers) != 1 || containers[0].Ports != "127.0.0.1:8080->80/tcp" {
		t.Fatalf("containers=%+v err=%v", containers, err)
	}
	images, err := c.Images(t.Context())
	if err != nil || len(images) != 2 || images[0].Tag != "latest" || images[1].Repository != "untagged" {
		t.Fatalf("images=%+v err=%v", images, err)
	}
	for _, action := range []func(context.Context, string) error{c.Start, c.Stop, c.Restart} {
		if err := action(t.Context(), "c"); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.RemoveContainer(t.Context(), "c", true); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveImage(t.Context(), "i", false); err != nil {
		t.Fatal(err)
	}
	logs, err := c.Logs(t.Context(), "c", 5)
	if err != nil || logs != "hello" {
		t.Fatalf("logs=%q err=%v", logs, err)
	}
	pretty, err := c.Inspect(t.Context(), "container", "c")
	if err != nil || !strings.Contains(pretty, "Tty") {
		t.Fatalf("inspect=%q err=%v", pretty, err)
	}
	if _, err := c.Inspect(t.Context(), "volume", "x"); err == nil {
		t.Fatal("unsupported inspect accepted")
	}
	if len(calls) == 0 {
		t.Fatal("no requests made")
	}
}

func TestU9DockerAPIErrorsAndHelpers(t *testing.T) {
	got, _ := splitTag("registry.example/x")
	if want := "registry.example/x"; got != want {
		t.Fatalf("splitTag repository=%q", got)
	}
	_, got = splitTag("registry.example/x:tag")
	if want := "tag"; got != want {
		t.Fatalf("splitTag tag=%q", got)
	}
	got, _ = splitTag("<none>:<none>")
	if want := "<none>"; got != want {
		t.Fatalf("splitTag none=%q", got)
	}
	for _, body := range [][]byte{{1}, {0, 0, 0, 0, 0, 0, 0, 5, 1}} {
		if _, err := demux(body); err == nil {
			t.Fatal("invalid demux accepted")
		}
	}
	for _, tc := range []struct {
		status, body string
		want         string
	}{{"404 Not Found", `{"message":"missing"}`, "missing"}, {"500 Internal Server Error", "plain", "plain"}} {
		if err := checkResponse(&http.Response{StatusCode: 500, Status: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("checkResponse=%v", err)
		}
	}
	sentinel := errors.New("transport")
	c := u9Client(func(r *http.Request) (*http.Response, error) {
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		return nil, sentinel
	})
	if _, err := c.Containers(t.Context(), true); !errors.Is(err, sentinel) && !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("transport error=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Ping(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error=%v", err)
	}
	for _, tc := range []struct {
		name    string
		handler u9RoundTripper
	}{
		{"missing version", func(*http.Request) (*http.Response, error) { return u9Response(200, ""), nil }},
		{"bad json", func(*http.Request) (*http.Response, error) {
			r := u9Response(200, "x")
			r.Header.Set("API-Version", "1")
			return r, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := u9Client(tc.handler)
			if _, err := c.Images(t.Context()); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	c = u9Client(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/_ping":
			q := u9Response(200, "")
			q.Header.Set("API-Version", "1")
			return q, nil
		case "/v1/containers/c/json":
			return u9Response(200, `{"Config":{"Tty":true}}`), nil
		case "/v1/containers/c/logs":
			return u9Response(200, "tty"), nil
		default:
			return u9Response(500, `{"message":"bad"}`), nil
		}
	})
	if got, err := c.Logs(t.Context(), "c", 1); err != nil || got != "tty" {
		t.Fatalf("tty logs=%q err=%v", got, err)
	}
	if _, err := c.Logs(t.Context(), "c", 1); err != nil {
		t.Fatal(err)
	}
}
